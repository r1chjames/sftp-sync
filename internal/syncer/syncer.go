package syncer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/exif"
	sftpclient "github.com/r1chjames/sftp-sync/internal/sftp"
	"github.com/r1chjames/sftp-sync/internal/state"
)

// SyncPhase describes the current stage of a sync cycle.
type SyncPhase string

const (
	PhaseIdle        SyncPhase = "idle"
	PhaseScanning    SyncPhase = "scanning"
	PhaseDownloading SyncPhase = "downloading"
	PhasePaused      SyncPhase = "paused"
	PhaseError       SyncPhase = "error"
)

// errBatchPaused reports that a download batch stopped early because the job
// was paused. It is neither a success nor a failure: files that were already
// copying have been committed, and the rest stay pending for the next resume.
var errBatchPaused = errors.New("download batch paused")

// byteProgressInterval throttles byte-progress status updates so the status
// mutex is not taken for every 32 KiB write of every worker.
const byteProgressInterval = 200 * time.Millisecond

// SyncStatus is a snapshot of the syncer's current state.
type SyncStatus struct {
	Phase                     SyncPhase
	Paused                    bool
	PausedBySchedule          bool
	LastSync                  time.Time
	LastSuccessfulSync        time.Time
	FilesTotal                int
	Pending                   int
	EligibleFiles             int
	BatchTotal                int
	Completed                 int
	Failed                    int
	Skipped                   int
	Remaining                 int
	BytesTotal                int64
	BytesCompleted            int64
	CurrentFile               string
	CurrentFileBytesTotal     int64
	CurrentFileBytesCompleted int64
	StartedAt                 time.Time
	LastError                 error
}

type sftpClient interface {
	EnsureConnected() error
	Walk(ctx context.Context, remotePath string) (sftpclient.WalkResult, error)
	DownloadTempProgress(remotePath, stagingDir string, progress func(copied int64) error) (string, error)
	HashRemote(ctx context.Context, remotePath string) (string, error)
	MarkStale()
	Close()
}

// Syncer polls an SFTP server and downloads new or changed files.
type Syncer struct {
	cfg      *config.Config
	client   sftpClient
	manifest *state.Manifest

	mu     sync.RWMutex
	status SyncStatus
	paused bool
	cancel context.CancelFunc
	done   chan struct{}

	// pauseCh wakes the run loop so it can reflect the paused state without
	// waiting out the current interval.
	pauseCh chan struct{}

	// syncNow carries coalesced immediate-sync requests. A buffered channel of
	// capacity one means any number of requests made while a cycle is running
	// collapse into a single follow-up cycle.
	syncNow chan struct{}

	// jitter supplies the random half of a retry backoff. It is a field so tests
	// can make backoff deterministic.
	jitter func() float64

	// hashRemote computes a remote file's content digest. It is a field so tests
	// can script digests without a server, in the same way syncFn is.
	hashRemote func(ctx context.Context, remotePath string) (string, error)

	// syncFn runs one cycle. It is a field so tests can drive the loop without
	// an SFTP server; production code always uses (*Syncer).sync.
	syncFn func(context.Context) error

	// onOutcome receives one history entry per settled file. Nil means no
	// history sink.
	onOutcome func(state.HistoryEntry)

	// limiter is shared by all download workers of this job. Nil means no
	// bandwidth limit.
	limiter *rateLimiter

	// schedule is the quiet-hours window. Nil means no schedule.
	schedule *quietHours

	// now supplies the clock for schedule checks. It is a field so tests can
	// make quiet-hours transitions deterministic.
	now func() time.Time
}

func New(cfg *config.Config) *Syncer {
	s := &Syncer{
		cfg:      cfg,
		client:   sftpclient.New(cfg),
		status:   SyncStatus{Phase: PhaseIdle},
		jitter:   defaultJitter,
		done:     make(chan struct{}),
		syncNow:  make(chan struct{}, 1),
		pauseCh:  make(chan struct{}, 1),
		limiter:  newRateLimiter(cfg.Sync.MaxBytesPerSec),
		schedule: newQuietHours(cfg.Sync.QuietHours),
		now:      time.Now,
	}
	s.syncFn = s.sync
	s.hashRemote = s.client.HashRemote
	return s
}

func (s *Syncer) clockNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// SetHistory installs the callback that receives one entry per file outcome.
func (s *Syncer) SetHistory(fn func(state.HistoryEntry)) {
	s.mu.Lock()
	s.onOutcome = fn
	s.mu.Unlock()
}

// recordHistory copies the callback under the lock so it is never invoked
// while holding mu.
func (s *Syncer) recordHistory(entry state.HistoryEntry) {
	s.mu.RLock()
	fn := s.onOutcome
	s.mu.RUnlock()
	if fn != nil {
		fn(entry)
	}
}

// Pause stops the job from starting new scans or downloads. A cycle that is
// already running is allowed to finish: files being copied are committed
// atomically, and files not yet started are left for the next resume. The
// status becomes paused once no cycle is running. Pause is idempotent.
func (s *Syncer) Pause() {
	s.mu.Lock()
	if s.paused {
		s.mu.Unlock()
		return
	}
	s.paused = true
	s.status.Paused = true
	s.mu.Unlock()

	// Wake the loop so a job waiting out its interval becomes paused now
	// rather than at the next tick.
	select {
	case s.pauseCh <- struct{}{}:
	default:
	}
}

// Resume clears the paused state and requests an immediate scan. Resume is
// idempotent.
func (s *Syncer) Resume() {
	s.mu.Lock()
	if !s.paused {
		s.mu.Unlock()
		return
	}
	s.paused = false
	s.status.Paused = false
	s.mu.Unlock()

	s.SyncNow()
}

// IsPaused reports whether the job is paused.
func (s *Syncer) IsPaused() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.paused
}

// markPaused publishes the paused phase and clears the in-flight file fields,
// because nothing is being transferred while paused.
func (s *Syncer) markPaused() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Phase = PhasePaused
	s.status.CurrentFile = ""
	s.status.CurrentFileBytesTotal = 0
	s.status.CurrentFileBytesCompleted = 0
}

// setPausedBySchedule publishes whether quiet hours are holding the job. It is
// deliberately separate from Paused so a manual pause remains distinguishable.
func (s *Syncer) setPausedBySchedule(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.PausedBySchedule = v
}

// shouldStopSubmitting reports whether a running download batch must stop
// taking on new files. Files already copying always finish.
func (s *Syncer) shouldStopSubmitting(ctx context.Context) bool {
	return ctx.Err() != nil || s.IsPaused()
}

// SyncNow requests an immediate sync cycle instead of waiting for the next
// interval tick. It never blocks: a request made while a cycle is already
// running is coalesced into a single follow-up cycle, so repeated calls cannot
// run two cycles concurrently.
func (s *Syncer) SyncNow() {
	select {
	case s.syncNow <- struct{}{}:
	default:
	}
}

// Start loads the manifest and begins the background polling loop.
func (s *Syncer) Start(ctx context.Context) error {
	m, err := state.Load(s.cfg.StatePath)
	if err != nil {
		return fmt.Errorf("load manifest: %w", err)
	}
	s.manifest = m

	// Startup is the only moment when no download of this job can be in flight,
	// so it is the only safe time to remove staging files a previous run left
	// behind.
	s.pruneStaging(s.cfg.LocalPath, time.Now())

	ctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	go s.run(ctx)
	return nil
}

// Stop signals the polling loop to exit and waits for it to finish.
func (s *Syncer) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	<-s.done
}

// Status returns a snapshot of the current sync state. Safe for concurrent use.
func (s *Syncer) Status() SyncStatus {
	s.mu.RLock()
	st := s.status
	s.mu.RUnlock()

	// A remote file can grow between the walk and the transfer, which would
	// otherwise publish more completed bytes than the batch total. Clamp the
	// published snapshot rather than the live counters so failure corrections
	// stay exact.
	if st.BytesTotal > 0 && st.BytesCompleted > st.BytesTotal {
		st.BytesCompleted = st.BytesTotal
	}
	return st
}

func (s *Syncer) beginScan() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Phase = PhaseScanning
	s.status.BatchTotal = 0
	s.status.Completed = 0
	s.status.Failed = 0
	s.status.Remaining = 0
	s.status.Pending = 0
	s.status.BytesTotal = 0
	s.status.BytesCompleted = 0
	s.status.CurrentFile = ""
	s.status.CurrentFileBytesTotal = 0
	s.status.CurrentFileBytesCompleted = 0
	s.status.StartedAt = time.Now()
}

func (s *Syncer) setEligibleFiles(total int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.EligibleFiles = total
	s.status.FilesTotal = total
}

func (s *Syncer) beginDownload(total int, totalBytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Phase = PhaseDownloading
	s.status.BatchTotal = total
	s.status.Remaining = total
	s.status.Pending = total
	s.status.BytesTotal = totalBytes
	s.status.BytesCompleted = 0
	s.status.Completed = 0
	s.status.Failed = 0
	s.status.Skipped = 0
}

// fileProgress tracks the bytes copied for one file and forwards deltas to the
// syncer. Updates are throttled so the status mutex is not taken on every write
// of every worker. Emitted bytes are always less than or equal to copied bytes,
// and flush reports any remainder.
type fileProgress struct {
	total    int64
	interval time.Duration
	now      func() time.Time
	record   func(delta, copied, total int64)
	ctx      context.Context
	limiter  *rateLimiter

	copied   int64
	reported int64
	lastEmit time.Time
}

// update records the cumulative byte count reported by a single file transfer.
// It matches the signature expected by sftp.DownloadTempProgress.
func (p *fileProgress) update(copied int64) error {
	delta := copied - p.copied
	p.copied = copied
	if delta > 0 && p.limiter != nil {
		if err := p.limiter.Wait(p.ctx, delta); err != nil {
			return err
		}
	}
	if copied == p.reported {
		return nil
	}
	if !p.lastEmit.IsZero() && p.now().Sub(p.lastEmit) < p.interval {
		return nil
	}
	p.emit()
	return nil
}

// flush reports bytes withheld by throttling. Call it before recording the
// file's outcome so a failure subtracts exactly what the file contributed.
func (p *fileProgress) flush() {
	p.emit()
}

// reset forgets what this attempt reported, so a retry starts a fresh file
// transfer rather than continuing the byte count of the attempt that failed.
func (p *fileProgress) reset() {
	p.copied = 0
	p.reported = 0
	p.lastEmit = time.Time{}
}

func (p *fileProgress) emit() {
	delta := p.copied - p.reported
	if delta <= 0 {
		return
	}
	p.reported = p.copied
	p.lastEmit = p.now()
	p.record(delta, p.copied, p.total)
}

// recordBytes adds newly copied bytes for an in-flight file to the batch
// totals. With several workers running, the per-file fields describe whichever
// file last reported and are best-effort by design.
func (s *Syncer) recordBytes(path string, delta, fileCopied, fileTotal int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if delta > 0 {
		s.status.BytesCompleted += delta
	}
	s.status.CurrentFile = path
	s.status.CurrentFileBytesCompleted = fileCopied
	s.status.CurrentFileBytesTotal = fileTotal
}

// discardStaged rolls back byte progress for a staged file dropped on pause or
// cancel, so it stays pending without counting as failed.
func (s *Syncer) discardStaged(path string, copied int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.BytesCompleted -= copied
	if s.status.BytesCompleted < 0 {
		s.status.BytesCompleted = 0
	}
	if s.status.CurrentFile == path {
		s.status.CurrentFile = ""
		s.status.CurrentFileBytesTotal = 0
		s.status.CurrentFileBytesCompleted = 0
	}
}

func (s *Syncer) setCurrentFile(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.CurrentFile = path
}

// recordFileResult updates the batch counters after a single file completes.
// fileBytes is the number of bytes copied for that file: on failure those
// bytes were written to a temp file that is removed, so they must not count
// towards completed bytes.
func (s *Syncer) recordFileResult(path string, err error, fileBytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.status.Failed++
		s.status.BytesCompleted -= fileBytes
		if s.status.BytesCompleted < 0 {
			s.status.BytesCompleted = 0
		}
	} else {
		s.status.Completed++
	}
	s.finishFileLocked(path)
}

// recordSkipOrFailure records the outcome of a file that was settled before it
// could be written: a skip for the collision policy, or a failure.
func (s *Syncer) recordSkipOrFailure(path string, err error) {
	if err != nil {
		s.recordFileResult(path, err, 0)
		return
	}
	s.recordSkipped(path)
}

// recordSkipped records a file the collision policy left alone. A skipped file
// counts as handled so it does not leave the batch looking unfinished, but it is
// not a success and never enters the manifest.
func (s *Syncer) recordSkipped(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Skipped++
	s.finishFileLocked(path)
}

// finishFileLocked retires one file from the batch counters.
func (s *Syncer) finishFileLocked(path string) {
	if s.status.Remaining > 0 {
		s.status.Remaining--
	}
	s.status.Pending = s.status.Remaining
	if s.status.CurrentFile == path {
		s.status.CurrentFile = ""
	}
}

func (s *Syncer) markSuccess() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.status.Phase = PhaseIdle
	s.status.LastSync = now
	s.status.LastSuccessfulSync = now
	s.status.LastError = nil
	s.status.CurrentFile = ""
}

func (s *Syncer) markFailure(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Phase = PhaseError
	s.status.LastSync = time.Now()
	s.status.LastError = err
}

// recordCycle applies the outcome of a single sync cycle to the status
// snapshot. A cycle cancelled by shutdown is not recorded as a failure:
// recording one would report an error for a job that was working correctly
// when the daemon was asked to stop.
func (s *Syncer) recordCycle(ctx context.Context, err error) {
	switch {
	case err == nil:
		s.markSuccess()
	case errors.Is(err, errBatchPaused):
		// Neither a success nor a failure: the remaining files stay pending
		// and are picked up after resume. The run loop sets the paused phase.
		log.Printf("sync paused: %v", err)
	case ctx.Err() != nil:
		log.Printf("sync interrupted: %v", err)
	default:
		log.Printf("sync error: %v", err)
		s.markFailure(err)
	}
}

func (s *Syncer) run(ctx context.Context) {
	defer close(s.done)

	// A reusable timer fires immediately so the first cycle runs at startup,
	// then paces later cycles. Reusing one timer instead of calling time.After
	// on every pass avoids leaving an abandoned timer behind on every tick.
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			s.client.Close()
			return
		case <-timer.C:
		case <-s.syncNow:
		case <-s.pauseCh:
		}

		// The timer is not needed while the cycle runs. Its pending value was
		// either consumed above or is drained here.
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}

		// Never start new work while paused. Resume sends a SyncNow request,
		// and shutdown cancels the context, so waiting here is safe.
		if s.IsPaused() {
			s.markPaused()
			continue
		}

		// Quiet hours gate every cycle start, including a manual SyncNow: the
		// request stays buffered and the cycle runs as soon as the window ends.
		// A manually paused job stays paused independently.
		if s.schedule != nil {
			if wait := s.schedule.UntilQuietEnd(s.clockNow()); wait > 0 {
				s.setPausedBySchedule(true)
				s.markPaused()
				if err := s.sleepFor(ctx, wait); err != nil {
					s.client.Close()
					return
				}
				s.setPausedBySchedule(false)
				// A SyncNow received while waiting is satisfied by the cycle
				// that starts now, so drain it before continuing.
				select {
				case <-s.syncNow:
				default:
				}
				if s.IsPaused() {
					s.markPaused()
					continue
				}
			}
		}

		s.recordCycle(ctx, s.syncFn(ctx))

		// A pause that arrived while this cycle ran takes effect now, without
		// scheduling another cycle.
		if s.IsPaused() {
			s.markPaused()
			continue
		}

		// A request that arrived while the cycle ran is served immediately;
		// otherwise wait a full interval.
		delay := s.cfg.Sync.Interval
		select {
		case <-s.syncNow:
			delay = 0
		default:
		}
		timer.Reset(delay)
	}
}

// partialScanError reports an incomplete walk: it logs every unreadable path the
// result kept, and returns a bounded summary so the cycle is visibly partial.
//
// A walk that read everything returns nil, so a healthy cycle is never marked
// failed by this.
func partialScanError(walk sftpclient.WalkResult) error {
	if walk.Complete() {
		return nil
	}

	for _, failure := range walk.Failures {
		log.Printf("could not read remote path %s: %v", failure.Path, failure.Err)
	}

	err := errors.New(walk.Summary())
	log.Printf("warning: %s", err)
	return err
}

func (s *Syncer) sync(ctx context.Context) error {
	s.beginScan()

	if err := s.client.EnsureConnected(); err != nil {
		return fmt.Errorf("connect: %w", err)
	}

	walk, err := s.client.Walk(ctx, s.cfg.SFTP.RemotePath)
	if err != nil {
		s.client.Close() // force reconnect on next poll
		return fmt.Errorf("walk %s: %w", s.cfg.SFTP.RemotePath, err)
	}

	// A walk that could not read part of the tree did not see the whole server.
	// Every unreadable path is logged as it is found, and the cycle is reported
	// as failed even when the files it did see synced correctly: no caller may
	// mistake a partial scan for an inventory of what the remote has.
	partialErr := partialScanError(walk)

	eligible, toDownload := s.selectForDownload(ctx, walk.Files)
	s.setEligibleFiles(eligible)

	if err := s.manifest.Save(); err != nil {
		log.Printf("warning: could not save manifest after adoption: %v", err)
	}

	if len(toDownload) > 0 {
		var batchBytes int64
		for _, f := range toDownload {
			batchBytes += f.Size
		}
		log.Printf("downloading %d new/changed file(s) (of %d eligible, %d bytes)", len(toDownload), eligible, batchBytes)

		// Refuse to start a batch the filesystem cannot hold. This is a guard
		// before the transfer rather than a promise: other processes and other
		// jobs share the filesystem, and the space can be gone by the time the
		// last file is written.
		if err := s.checkSpace(s.cfg.LocalPath, batchBytes); err != nil {
			return err
		}

		s.beginDownload(len(toDownload), batchBytes)
		result, err := s.downloadAll(ctx, toDownload)
		if err != nil {
			return err
		}
		log.Printf("batch finished: %d synced, %d skipped, %d failed of %d",
			result.Completed, result.Skipped, result.Failed, result.Attempted)
	} else {
		log.Printf("up to date — %d eligible remote file(s)", eligible)
	}

	// A download failure is the more urgent problem and is reported ahead of a
	// partial scan, which the log records either way.
	if partialErr != nil && ctx.Err() == nil {
		return partialErr
	}

	return nil
}

func (s *Syncer) selectForDownload(ctx context.Context, remoteFiles []sftpclient.RemoteFile) (int, []sftpclient.RemoteFile) {
	var toDownload []sftpclient.RemoteFile
	eligible := 0
	for _, f := range remoteFiles {
		if ctx.Err() != nil {
			// Stopping is the caller's business, but there is no point
			// inspecting further files, and in hash mode each inspection can
			// read a remote file.
			break
		}

		if !s.matchesFilter(f.Path) || !s.cfg.MatchesMTime(f.MTime) {
			continue
		}
		eligible++
		entry, ok := s.manifest.Get(f.Path)
		if ok && entry.MTime.Equal(f.MTime) && entry.Size == f.Size {
			continue
		}

		if !ok {
			// A file the manifest has never seen may still be on disk from a
			// previous run, an interrupted manifest write, or a user copying it
			// there. Adopt it only when it can be shown to be the same file, so
			// an empty or truncated local file is not recorded as a synced photo.
			adoptPath := s.localPath(f.Path)
			adopted, digest, err := s.adoptable(ctx, f, adoptPath)
			switch {
			case err != nil:
				log.Printf("could not check existing local file %s: %v", adoptPath, err)
			case adopted:
				log.Printf("adopting existing local file: %s", f.Path)
				s.manifest.Set(f.Path, entryFor(f, adoptPath, digest))
				continue
			}
		}

		toDownload = append(toDownload, f)
	}
	return eligible, toDownload
}

func (s *Syncer) downloadAll(ctx context.Context, files []sftpclient.RemoteFile) (batchResult, error) {
	results := make(chan downloadOutcome, len(files))
	sem := make(chan struct{}, s.cfg.Sync.Workers)
	var wg sync.WaitGroup

	// One destination table per batch, so workers cannot choose the same path.
	destinations := newBatchDestinations(s.manifest.Entries)

	// Files sharing a remote dir and case-insensitive stem (RAW+JPEG, HEIC+MOV,
	// XMP/AAE sidecars) are processed by one worker so they land in the same
	// date folder. The set comes from sync.group_sidecars; recorded manifest
	// destinations still win per file, so pairs split by an earlier sync are not
	// moved.
	var groups [][]sftpclient.RemoteFile
	if s.cfg.Sync.ShouldGroupSidecars() {
		groups = groupFiles(files)
	} else {
		groups = make([][]sftpclient.RemoteFile, len(files))
		for i, f := range files {
			groups[i] = []sftpclient.RemoteFile{f}
		}
	}

	for _, group := range groups {
		if s.shouldStopSubmitting(ctx) {
			break
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(group []sftpclient.RemoteFile) {
			defer wg.Done()
			defer func() { <-sem }()

			s.processGroup(ctx, group, destinations, results)
		}(group)
	}

	wg.Wait()
	close(results)

	collected := make([]downloadOutcome, 0, len(files))
	for r := range results {
		collected = append(collected, r)
	}

	result := s.applyDownloadOutcomes(collected, len(collected), len(files))

	if err := s.manifest.Save(); err != nil {
		log.Printf("warning: could not save manifest: %v", err)
	}

	if err := result.failureError(); err != nil {
		return result, err
	}
	return result, incompleteBatchError(len(collected), len(files), ctx.Err())
}

// stagedFile is one group member downloaded to a temp path, awaiting placement.
type stagedFile struct {
	file sftpclient.RemoteFile
	tmp  string
	// digest is the verified content hash, empty unless sha256 mode ran.
	digest string
	// date is the EXIF capture date when readable, zero otherwise.
	date time.Time
	// copied counts the bytes staged for this file.
	copied int64
}

// processGroup downloads every member of a dir+stem group, then places them in
// one shared date folder so pairs are never split across folders. Members that
// are settled or placed report one outcome; members dropped on interruption
// stay pending and report none.
func (s *Syncer) processGroup(ctx context.Context, group []sftpclient.RemoteFile, destinations *batchDestinations, results chan<- downloadOutcome) {
	staged, groupDate, interrupted := s.stageGroup(ctx, group, destinations, results)
	if interrupted {
		// A pause or cancel mid-group must not leave staged temp files behind.
		// Discarded members stay pending (not failed/recorded) and are retried
		// after resume, with no manifest entry and no destination claim.
		for _, st := range staged {
			os.Remove(st.tmp)
			s.discardStaged(st.file.Path, st.copied)
		}
		return
	}
	if len(staged) == 0 {
		return
	}
	if placed := s.placeStaged(staged, groupDate, destinations, results); placed > 0 && len(group) > 1 {
		log.Printf("synced group %s (%d file(s))", groupStem(group[0].Path), placed)
	}
}

// stageGroup settles folder_structure "none" collisions up front, then downloads
// each member to a temp file. Files settled before staging report their outcome
// directly; staged files are returned for placement. Members never started
// report nothing and stay pending for the next cycle.
func (s *Syncer) stageGroup(ctx context.Context, group []sftpclient.RemoteFile, destinations *batchDestinations, results chan<- downloadOutcome) ([]stagedFile, time.Time, bool) {
	var staged []stagedFile
	var groupDate time.Time
	for _, f := range group {
		if s.shouldStopSubmitting(ctx) {
			return staged, groupDate, true
		}
		s.setCurrentFile(f.Path)

		// With no EXIF folder structure the destination does not depend on
		// the file's contents, so a collision is settled before the transfer.
		// That matters most for skipped files: without it, every poll would
		// download a file only to discard it again.
		if s.cfg.Sync.FolderStructure == "none" {
			destination, skipped, err := destinations.resolve(
				s.cfg.Sync.CollisionPolicy, f.Path, s.localPath(f.Path))
			if skipped || err != nil {
				s.recordSkipOrFailure(f.Path, err)
				results <- downloadOutcome{file: f, skipped: skipped, err: err}
				continue
			}
			_ = destination // re-resolved at placement, which is idempotent
		}

		fp := &fileProgress{
			total:    f.Size,
			interval: byteProgressInterval,
			now:      time.Now,
			record:   func(delta, copied, total int64) { s.recordBytes(f.Path, delta, copied, total) },
			ctx:      ctx,
			limiter:  s.limiter,
		}

		// Stage the download to a temp file so we can inspect it. Transient
		// failures are retried with backoff; each attempt restarts the file
		// from the beginning, so a partial attempt is not progress.
		var digest string
		tmpPath, err := s.downloadWithRetries(ctx, f.Path, fp, func() (string, error) {
			tmp, err := s.client.DownloadTempProgress(f.Path, s.cfg.LocalPath, fp.update)
			if err != nil {
				return "", err
			}
			if s.cfg.Sync.Verify != config.VerifySHA256 {
				return tmp, nil
			}

			// Verify while the bytes are still in the staging file, so a
			// corrupted transfer never reaches the destination and the retry
			// has nothing to clean up there.
			verified, err := s.verifyDownload(ctx, f.Path, tmp)
			if err != nil {
				os.Remove(tmp)
				return "", err
			}
			digest = verified
			return tmp, nil
		})
		if err != nil {
			s.recordFileResult(f.Path, err, fp.copied)
			results <- downloadOutcome{file: f, err: err}
			continue
		}

		// The first readable capture date in the group wins the shared folder,
		// so a sidecar without EXIF data still follows the photo's folder.
		var date time.Time
		if captureDate, exifErr := exif.Date(tmpPath); exifErr == nil {
			date = captureDate
			if groupDate.IsZero() {
				groupDate = captureDate
			}
		}
		staged = append(staged, stagedFile{file: f, tmp: tmpPath, digest: digest, date: date, copied: fp.copied})
	}
	return staged, groupDate, false
}

// placeStaged moves staged members into their final destinations. Members whose
// destination was recorded by an earlier sync keep it, so pairs split by an
// earlier sync are updated in place rather than moved together.
func (s *Syncer) placeStaged(staged []stagedFile, groupDate time.Time, destinations *batchDestinations, results chan<- downloadOutcome) int {
	var groupDir string
	if !groupDate.IsZero() && s.cfg.Sync.FolderStructure != "none" {
		groupDir = filepath.Dir(s.datePath(staged[0].file.Path, groupDate))
	}
	placed := 0
	for _, st := range staged {
		desired := s.localPath(st.file.Path)
		switch {
		case groupDir != "":
			desired = filepath.Join(groupDir, filepath.Base(st.file.Path))
		case !st.date.IsZero():
			desired = s.datePath(st.file.Path, st.date)
		}

		// Settle the destination before the final rename. Resolution is
		// idempotent for a file that already holds a claim.
		finalPath, skipped, err := destinations.resolve(
			s.cfg.Sync.CollisionPolicy, st.file.Path, desired)
		if skipped || err != nil {
			os.Remove(st.tmp)
			s.recordSkipOrFailure(st.file.Path, err)
			results <- downloadOutcome{file: st.file, skipped: skipped, err: err}
			continue
		}

		// Ensure destination directory exists, then place the file.
		if err := os.MkdirAll(filepath.Dir(finalPath), 0755); err != nil {
			os.Remove(st.tmp)
			err = fmt.Errorf("mkdir: %w", err)
			s.recordFileResult(st.file.Path, err, st.copied)
			results <- downloadOutcome{file: st.file, err: err}
			continue
		}

		if err := os.Rename(st.tmp, finalPath); err != nil {
			os.Remove(st.tmp)
			err = fmt.Errorf("rename: %w", err)
			s.recordFileResult(st.file.Path, err, st.copied)
			results <- downloadOutcome{file: st.file, err: err}
			continue
		}

		// Set the file modification time to the capture date when available.
		mtime := st.file.MTime
		if !st.date.IsZero() {
			mtime = st.date
		}
		if err := os.Chtimes(finalPath, mtime, mtime); err != nil {
			log.Printf("warning: could not set file times for %s: %v", finalPath, err)
		}

		s.recordFileResult(st.file.Path, nil, st.copied)
		results <- downloadOutcome{file: st.file, localPath: finalPath, digest: st.digest}
		placed++
	}
	return placed
}

// applyDownloadOutcomes records each worker's outcome and updates the manifest.
// It runs after the workers finish, so the manifest has a single writer, and it
// is separate from downloadAll so the manifest and batch bookkeeping can be
// tested without a live SFTP server.
func (s *Syncer) applyDownloadOutcomes(outcomes []downloadOutcome, attempted, total int) batchResult {
	result := batchResult{Attempted: attempted, Total: total}

	for _, r := range outcomes {
		if r.err != nil {
			result.Failed++
			result.Failures = append(result.Failures, fileFailure{Path: r.file.Path, Err: r.err})
			log.Printf("download failed %s: %v", r.file.Path, r.err)
			s.recordHistory(state.HistoryEntry{
				Time:    s.clockNow(),
				Path:    r.file.Path,
				Outcome: state.OutcomeFailed,
				Error:   truncateText(r.err.Error(), maxFailureDetail),
			})
			continue
		}
		if r.skipped {
			result.Skipped++
			s.recordHistory(state.HistoryEntry{
				Time:    s.clockNow(),
				Path:    r.file.Path,
				Outcome: state.OutcomeSkipped,
			})
			continue
		}

		result.Completed++
		log.Printf("synced: %s", r.file.Path)
		s.manifest.Set(r.file.Path, entryFor(r.file, r.localPath, r.digest))
		entry := state.HistoryEntry{
			Time:    s.clockNow(),
			Path:    r.file.Path,
			Outcome: state.OutcomeImported,
			Bytes:   r.file.Size,
		}
		if r.localPath != "" && filepath.Base(r.localPath) != filepath.Base(r.file.Path) {
			entry.Outcome = state.OutcomeRenamed
			entry.Detail = filepath.Base(r.localPath)
		}
		s.recordHistory(entry)
	}

	return result
}

// batchResult is what one download batch produced.
//
// It exists so a partially failed batch can be reported with a bounded summary:
// one huge batch of failures must not turn into an unbounded status or API
// response, and the detail belongs in the log.
type batchResult struct {
	Attempted int
	Total     int
	Completed int
	Skipped   int
	Failed    int
	// Failures holds one entry per failed file, in worker-completion order.
	Failures []fileFailure
}

// fileFailure is one file's failure, kept for the aggregate summary.
type fileFailure struct {
	Path string
	Err  error
}

// downloadOutcome is what one worker produced for one file.
type downloadOutcome struct {
	file      sftpclient.RemoteFile
	localPath string
	// digest is the verified content hash, empty unless sha256 mode ran.
	digest  string
	skipped bool
	err     error
}

// failureError summarises a failed batch for the job status.
//
// The summary names the first failure and counts the rest, and each error is
// bounded, so the string cannot grow with the size of the batch.
func (r batchResult) failureError() error {
	if r.Failed == 0 {
		return nil
	}

	first := r.Failures[0]
	head := fmt.Sprintf("%d of %d file(s) failed", r.Failed, r.Attempted)
	if r.Failed > 1 {
		head += fmt.Sprintf(" (%d more in the daemon log)", r.Failed-1)
	}
	head += fmt.Sprintf("; first %s", first.Path)

	// A normal error is wrapped, so a caller can still inspect the cause. An
	// error long enough to matter is truncated instead, which necessarily drops
	// the chain: the text that would have to be preserved is what is being
	// bounded. Either way the returned string is bounded by the header plus
	// maxFailureDetail, whatever the batch size was.
	if len(first.Err.Error()) <= maxFailureDetail {
		return fmt.Errorf("%s: %w", head, first.Err)
	}
	return fmt.Errorf("%s: %s", head, truncateText(first.Err.Error(), maxFailureDetail))
}

// incompleteBatchError describes a batch that stopped before every file was
// attempted. A batch that attempted every file is never an error, even when
// cancellation arrives while the last worker finishes. With a live context the
// stop was caused by a pause, which is not a failure.
func incompleteBatchError(attempted, total int, ctxErr error) error {
	if attempted >= total {
		return nil
	}
	if ctxErr != nil {
		return fmt.Errorf("batch interrupted: %d of %d file(s) not attempted: %w", total-attempted, total, ctxErr)
	}
	return errBatchPaused
}

func (s *Syncer) localPath(remotePath string) string {
	rel := strings.TrimPrefix(remotePath, s.cfg.SFTP.RemotePath)
	rel = strings.TrimPrefix(rel, "/")
	return filepath.Join(s.cfg.LocalPath, filepath.FromSlash(rel))
}

// datePath returns the local destination path derived from a capture date,
// organised according to the configured folder_structure. The filename is
// preserved from the original remote path.
func (s *Syncer) datePath(remotePath string, date time.Time) string {
	name := filepath.Base(remotePath)
	switch s.cfg.Sync.FolderStructure {
	case "year":
		return filepath.Join(s.cfg.LocalPath, date.Format("2006"), name)
	case "year_month":
		return filepath.Join(s.cfg.LocalPath, date.Format("2006"), date.Format("01"), name)
	case "year_month_day":
		return filepath.Join(s.cfg.LocalPath, date.Format("2006"), date.Format("01"), date.Format("02"), name)
	default:
		return s.localPath(remotePath)
	}
}

func (s *Syncer) matchesFilter(path string) bool {
	return s.cfg.MatchesPath(path)
}
