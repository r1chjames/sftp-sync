//go:build darwin

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/getlantern/systray"
	"github.com/r1chjames/sftp-sync/internal/apiclient"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/menubar"
	"github.com/r1chjames/sftp-sync/internal/notify"
)

const maxSlots = 10

// jobSlot is one job's group of menu rows.
//
// The row text is produced by the pure helpers in internal/menubar; this type
// only pushes it into systray. The job it currently displays is guarded by a
// mutex because it is written by the refresh goroutine and read by the click
// handlers, and every control action resolves its target through snapshot so a
// click always acts on the job the slot showed when it was clicked.
type jobSlot struct {
	header      *systray.MenuItem
	state       *systray.MenuItem
	currentFile *systray.MenuItem
	lastSuccess *systray.MenuItem
	errorRow    *systray.MenuItem
	actionRow   *systray.MenuItem

	pauseBtn   *systray.MenuItem
	resumeBtn  *systray.MenuItem
	syncBtn    *systray.MenuItem
	revealBtn  *systray.MenuItem
	copyErrBtn *systray.MenuItem
	removeBtn  *systray.MenuItem

	mu          sync.Mutex
	job         daemon.JobResponse
	occupied    bool
	actionError string
}

// slotRender is everything a slot pushes into systray in one pass.
type slotRender struct {
	view     menubar.SlotView
	controls menubar.SlotControls
	reveal   bool
	copyErr  bool
}

// renderValues builds everything the slot displays. Callers must hold s.mu.
func (s *jobSlot) renderValues() slotRender {
	return slotRender{
		view:     menubar.JobSlotView(s.job, s.actionError),
		controls: menubar.SlotControlsFor(s.job.Status.Paused),
		reveal:   menubar.RevealableDestination(s.job) != "",
		copyErr:  menubar.CopyableError(s.job, s.actionError) != "",
	}
}

// snapshot returns the job the slot currently displays, and whether the slot is
// showing anything at all.
func (s *jobSlot) snapshot() (daemon.JobResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.job, s.occupied
}

// copyableError returns the error text this slot can copy, or "" when there is
// nothing to copy.
func (s *jobSlot) copyableError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return menubar.CopyableError(s.job, s.actionError)
}

// show renders a job into the slot, hiding rows that have nothing to say.
func (s *jobSlot) show(j daemon.JobResponse) {
	s.mu.Lock()
	s.job = j
	s.occupied = true
	values := s.renderValues()
	s.mu.Unlock()

	s.render(values)
}

// clear empties the slot, used when the job list shrinks.
func (s *jobSlot) clear() {
	s.mu.Lock()
	s.job = daemon.JobResponse{}
	s.occupied = false
	s.actionError = ""
	s.mu.Unlock()

	s.header.Hide()
	s.state.Hide()
	s.currentFile.Hide()
	s.lastSuccess.Hide()
	s.errorRow.Hide()
	s.actionRow.Hide()
	for _, item := range s.controls() {
		item.Hide()
	}
}

// controls returns every clickable control row in this slot.
func (s *jobSlot) controls() []*systray.MenuItem {
	return []*systray.MenuItem{s.pauseBtn, s.resumeBtn, s.syncBtn, s.revealBtn, s.copyErrBtn, s.removeBtn}
}

func (s *jobSlot) render(values slotRender) {
	s.header.SetTitle(values.view.Header)
	s.state.SetTitle(values.view.State)
	s.lastSuccess.SetTitle(values.view.LastSuccess)
	setOptionalTitle(s.currentFile, values.view.CurrentFile)
	setOptionalTitle(s.errorRow, values.view.Error)
	setOptionalTitle(s.actionRow, values.view.ActionError)

	setOptionalTitle(s.pauseBtn, visibleTitle(values.controls.ShowPause, "  Pause"))
	setOptionalTitle(s.resumeBtn, visibleTitle(values.controls.ShowResume, "  Resume"))
	setOptionalTitle(s.syncBtn, "  Sync Now")
	setOptionalTitle(s.revealBtn, visibleTitle(values.reveal, "  Reveal Destination in Finder"))
	setOptionalTitle(s.copyErrBtn, visibleTitle(values.copyErr, "  Copy Error"))
	setOptionalTitle(s.removeBtn, "  Remove Job…")

	s.header.Show()
	s.state.Show()
	s.lastSuccess.Show()
}

// visibleTitle returns the row title when the row should be visible, and "" to
// keep it hidden.
func visibleTitle(visible bool, title string) string {
	if !visible {
		return ""
	}
	return title
}

// setActionError stores a failed control request so the next render shows it.
func (s *jobSlot) setActionError(message string) {
	s.mu.Lock()
	s.actionError = message
	values := s.renderValues()
	s.mu.Unlock()

	s.render(values)
}

// clearActionError drops a previous failure, so it does not outlive the action
// that produced it.
func (s *jobSlot) clearActionError() {
	s.setActionError("")
}

// setControlsEnabled disables a slot's clickable rows while a request is in
// flight, so a double click cannot start a second request.
func (s *jobSlot) setControlsEnabled(enabled bool) {
	for _, item := range s.controls() {
		if enabled {
			item.Enable()
			continue
		}
		item.Disable()
	}
}

// setOptionalTitle shows a row only when it has content, so empty rows never
// take up space in the menu.
func setOptionalTitle(item *systray.MenuItem, title string) {
	if title == "" {
		item.Hide()
		return
	}
	item.SetTitle(title)
	item.Show()
}

type appMenu struct {
	daemonStatus      *systray.MenuItem
	notice            *systray.MenuItem
	noJobs            *systray.MenuItem
	slots             [maxSlots]jobSlot
	pageLabel         *systray.MenuItem
	prevPageItem      *systray.MenuItem
	nextPageItem      *systray.MenuItem
	pageMu            sync.Mutex
	page              int
	totalPages        int
	dashboardItem     *systray.MenuItem
	addWizardItem     *systray.MenuItem
	addItem           *systray.MenuItem
	stopAllItem       *systray.MenuItem
	startDaemonItem   *systray.MenuItem
	openLogItem       *systray.MenuItem
	refreshItem       *systray.MenuItem
	notificationsItem *systray.MenuItem
	launchAtLoginItem *systray.MenuItem
	checkUpdatesItem  *systray.MenuItem
	updateItem        *systray.MenuItem
	updateMu          sync.Mutex
	updateURL         string
	versionItem       *systray.MenuItem

	prefsMu   sync.Mutex
	prefs     menubar.Prefs
	prefsPath string

	ui *uiProcess

	tracker   *notify.Tracker
	notifier  notify.Notifier
	trackerMu sync.Mutex
	quitItem  *systray.MenuItem
}

func buildMenu() *appMenu {
	m := &appMenu{ui: &uiProcess{}}
	m.tracker = notify.NewTracker()

	home, _ := os.UserHomeDir()
	if home != "" {
		m.prefsPath = menubar.PrefsPath(home)
		m.prefs = menubar.LoadPrefs(m.prefsPath)
	} else {
		m.prefs = menubar.DefaultPrefs()
	}
	launchAtLogin := home != "" && menubar.LaunchAtLoginEnabled(menubar.LaunchAgentPlistPath(home))

	m.daemonStatus = systray.AddMenuItem("Daemon: starting…", "")
	m.daemonStatus.Disable()
	m.notice = systray.AddMenuItem("", "")
	m.notice.Disable()
	m.notice.Hide()
	systray.AddSeparator()

	for i := range m.slots {
		s := &m.slots[i]
		s.header = systray.AddMenuItem("", "")
		s.header.Disable()
		s.state = systray.AddMenuItem("", "")
		s.state.Disable()
		s.currentFile = systray.AddMenuItem("", "")
		s.currentFile.Disable()
		s.lastSuccess = systray.AddMenuItem("", "")
		s.lastSuccess.Disable()
		s.errorRow = systray.AddMenuItem("", "")
		s.errorRow.Disable()
		s.actionRow = systray.AddMenuItem("", "")
		s.actionRow.Disable()

		s.pauseBtn = systray.AddMenuItem("  Pause", "Stop starting new scans and downloads for this job")
		s.resumeBtn = systray.AddMenuItem("  Resume", "Clear the paused state and scan this job now")
		s.syncBtn = systray.AddMenuItem("  Sync Now", "Scan and download new files for this job now")
		s.revealBtn = systray.AddMenuItem("  Reveal Destination in Finder", "Open this job's local destination directory")
		s.copyErrBtn = systray.AddMenuItem("  Copy Error", "Copy this job's error to the clipboard")
		// Remove is destructive and comes last, after the non-destructive
		// controls, so it is not clicked by accident.
		s.removeBtn = systray.AddMenuItem("  Remove Job…", "Stop and remove this job. This cannot be undone.")
		s.clear()
	}

	m.pageLabel = systray.AddMenuItem("", "")
	m.pageLabel.Disable()
	m.pageLabel.Hide()
	m.prevPageItem = systray.AddMenuItem("Previous Page", "Show the previous page of jobs")
	m.prevPageItem.Hide()
	m.nextPageItem = systray.AddMenuItem("Next Page", "Show the next page of jobs")
	m.nextPageItem.Hide()

	m.noJobs = systray.AddMenuItem("No jobs — add one from the menu to get started", "")
	m.noJobs.Disable()

	systray.AddSeparator()
	m.dashboardItem = systray.AddMenuItem("Open Dashboard…", "Open the sftpsync web dashboard in your browser")
	m.addWizardItem = systray.AddMenuItem("Add Job (Web Wizard)…", "Open the dashboard at the new-job wizard")
	m.addItem = systray.AddMenuItem("Add Job from YAML…", "Select a config file to start a new sync job")
	m.stopAllItem = systray.AddMenuItem("Stop All Syncs", "Stop the sync daemon and all running jobs")
	m.startDaemonItem = systray.AddMenuItem("Start Daemon", "Start the sync daemon")
	m.startDaemonItem.Hide()
	m.openLogItem = systray.AddMenuItem("Open Daemon Log", "Open the sync daemon's log file")
	m.refreshItem = systray.AddMenuItem("Refresh Status", "Fetch the latest job status now")
	m.notificationsItem = systray.AddMenuItemCheckbox("Notifications", "Show desktop notifications when a sync finishes or fails", true)
	m.checkUpdatesItem = systray.AddMenuItemCheckbox("Check for Updates", "Check GitHub Releases for a newer version (at most once a day)", m.prefs.CheckForUpdates)
	m.launchAtLoginItem = systray.AddMenuItemCheckbox("Launch at Login", "Start sftpsyncbar automatically when you log in", launchAtLogin)
	systray.AddSeparator()
	m.updateItem = systray.AddMenuItem("", "Open the release page in your browser")
	m.updateItem.Hide()
	m.applyUpdateNotice()
	m.versionItem = systray.AddMenuItem("", "")
	m.versionItem.Disable()
	if label := menubar.VersionLabel(version); label != "" {
		m.versionItem.SetTitle(label)
		m.versionItem.Show()
	} else {
		m.versionItem.Hide()
	}
	m.quitItem = systray.AddMenuItem("Quit", "Quit sftpsync menu bar app")

	return m
}

// uiProcess tracks the `sftpsync ui` dashboard server this app spawned.
type uiProcess struct {
	mu  sync.Mutex
	cmd *exec.Cmd
}

func (u *uiProcess) set(cmd *exec.Cmd) {
	u.mu.Lock()
	u.cmd = cmd
	u.mu.Unlock()
}

func (u *uiProcess) stop() {
	u.mu.Lock()
	cmd := u.cmd
	u.cmd = nil
	u.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// setNotice reports a menu-level failure, such as a job that could not be added
// or a daemon that would not start. It stays until the next attempt, because a
// refresh must not wipe it before it can be read.
func (m *appMenu) setNotice(message string) {
	if message == "" {
		m.clearNotice()
		return
	}
	m.notice.SetTitle("  ⚠ " + message)
	m.notice.Show()
}

func (m *appMenu) clearNotice() {
	m.notice.SetTitle("")
	m.notice.Hide()
}

func (m *appMenu) toggleNotifications() {
	m.trackerMu.Lock()
	m.tracker.Enabled = !m.tracker.Enabled
	enabled := m.tracker.Enabled
	m.trackerMu.Unlock()
	if enabled {
		m.notificationsItem.Check()
	} else {
		m.notificationsItem.Uncheck()
	}
}

func (m *appMenu) notifyTracker(jobs []daemon.JobResponse) {
	m.trackerMu.Lock()
	events := m.tracker.Update(jobs)
	m.trackerMu.Unlock()
	if len(events) == 0 {
		return
	}
	go func() {
		for _, ev := range events {
			if err := m.notifier.Send(ev); err != nil {
				log.Printf("desktop notification failed: %v", err)
			}
		}
	}()
}

// update refreshes the menu to reflect the current job list.
// Safe to call from any goroutine.
func (m *appMenu) update(jobs []daemon.JobResponse, err error) {
	// The title carries the overall state: an aggregate percentage while jobs
	// are downloading, and a marker for active, paused, or failed jobs. An empty
	// title restores the icon-only menu bar.
	status := menubar.MenuStatusFor(jobs)
	systray.SetTitle(status.Title)
	systray.SetTooltip(status.Tooltip)

	if err != nil {
		m.daemonStatus.SetTitle("Daemon: Not Running ●")
		m.addItem.Disable()
		m.addWizardItem.Disable()
		m.stopAllItem.Hide()
		m.startDaemonItem.Show()
		m.showNoJobs()
		return
	}
	m.daemonStatus.SetTitle("Daemon: Running ●")
	m.addItem.Enable()
	m.addWizardItem.Enable()
	m.stopAllItem.Show()
	m.startDaemonItem.Hide()

	m.notifyTracker(jobs)

	totalPages := menubar.TotalPages(len(jobs), maxSlots)
	m.pageMu.Lock()
	m.page = menubar.ClampPage(m.page, totalPages)
	m.totalPages = totalPages
	page := m.page
	m.pageMu.Unlock()

	visible := menubar.PageSlice(jobs, page, maxSlots)
	for i := range m.slots {
		s := &m.slots[i]
		if i >= len(visible) {
			s.clear()
			continue
		}
		s.show(visible[i])
	}

	// Paginate rather than hide jobs: show which page is shown and let the
	// user step through the rest.
	if len(jobs) > maxSlots {
		m.pageLabel.SetTitle(menubar.PageLabel(page, totalPages, len(jobs)))
		m.pageLabel.Show()
		prev, next := menubar.PageNav(page, totalPages)
		m.setNavItem(m.prevPageItem, prev)
		m.setNavItem(m.nextPageItem, next)
	} else {
		m.pageLabel.Hide()
		m.prevPageItem.Hide()
		m.nextPageItem.Hide()
	}

	if len(jobs) == 0 {
		m.showNoJobs()
	} else {
		m.noJobs.Hide()
	}
}

// setNavItem shows a page navigation row and enables it only when the page
// exists.
func (m *appMenu) setNavItem(item *systray.MenuItem, enabled bool) {
	item.Show()
	if enabled {
		item.Enable()
		return
	}
	item.Disable()
}

func (m *appMenu) showNoJobs() {
	for i := range m.slots {
		m.slots[i].clear()
	}
	m.pageLabel.Hide()
	m.prevPageItem.Hide()
	m.nextPageItem.Hide()
	m.noJobs.Show()
}

// stepPage moves the job page and refreshes the menu.
func (m *appMenu) stepPage(delta int, r *refresher) {
	m.pageMu.Lock()
	m.page = menubar.ClampPage(m.page+delta, m.totalPages)
	m.pageMu.Unlock()
	r.now()
}

// openDashboard launches `sftpsync ui`, which serves the dashboard and opens
// the browser itself. It runs in the background so the menu bar never freezes.
func (m *appMenu) openDashboard() {
	m.clearNotice()
	bin, err := findSftpsyncBinary()
	if err != nil {
		m.setNotice(fmt.Sprintf("open dashboard failed: sftpsync not found: %v", err))
		return
	}
	cmd := exec.Command(bin, "ui")
	if err := cmd.Start(); err != nil {
		m.setNotice(fmt.Sprintf("open dashboard failed: %v", err))
		return
	}
	m.ui.set(cmd)
}

// openWizard launches `sftpsync ui --no-open`, reads the URL it prints, and
// opens the new-job wizard in the browser.
func (m *appMenu) openWizard() {
	m.clearNotice()
	bin, err := findSftpsyncBinary()
	if err != nil {
		m.setNotice(fmt.Sprintf("open dashboard failed: sftpsync not found: %v", err))
		return
	}
	cmd := exec.Command(bin, "ui", "--no-open")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.setNotice(fmt.Sprintf("open dashboard failed: %v", err))
		return
	}
	if err := cmd.Start(); err != nil {
		m.setNotice(fmt.Sprintf("open dashboard failed: %v", err))
		return
	}
	m.ui.set(cmd)
	go func() {
		defer stdout.Close()
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			if target := menubar.JobWizardURL(scanner.Text()); target != "" {
				if err := openPath(target); err != nil {
					m.setNotice(fmt.Sprintf("open dashboard failed: %v", err))
				}
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()
}

// applyUpdateNotice renders the subtle update row from the saved latest tag.
func (m *appMenu) applyUpdateNotice() {
	m.prefsMu.Lock()
	latest := m.prefs.LatestTag
	m.prefsMu.Unlock()
	notice, pageURL := menubar.UpdateNotice(version, latest)
	m.updateMu.Lock()
	m.updateURL = pageURL
	m.updateMu.Unlock()
	if notice == "" {
		m.updateItem.SetTitle("")
		m.updateItem.Hide()
		return
	}
	m.updateItem.SetTitle(notice)
	m.updateItem.Show()
}

// toggleCheckForUpdates flips the opt-out preference and persists it.
func (m *appMenu) toggleCheckForUpdates() {
	m.prefsMu.Lock()
	m.prefs.CheckForUpdates = !m.prefs.CheckForUpdates
	prefs := m.prefs
	path := m.prefsPath
	m.prefsMu.Unlock()

	if prefs.CheckForUpdates {
		m.checkUpdatesItem.Check()
	} else {
		m.checkUpdatesItem.Uncheck()
		m.updateMu.Lock()
		m.updateURL = ""
		m.updateMu.Unlock()
		m.updateItem.Hide()
	}
	if path != "" {
		if err := menubar.SavePrefs(path, prefs); err != nil {
			log.Printf("save menubar prefs failed: %v", err)
		}
	}
	if prefs.CheckForUpdates {
		go m.checkForUpdate(true)
	}
}

// checkForUpdate checks GitHub Releases in the background, silently ignoring
// network failures. The result is cached so it only checks once a day unless
// forced by the user turning the preference back on.
func (m *appMenu) checkForUpdate(force bool) {
	m.prefsMu.Lock()
	prefs := m.prefs
	path := m.prefsPath
	m.prefsMu.Unlock()
	if path == "" || !prefs.CheckForUpdates {
		return
	}
	now := time.Now()
	if !force && !menubar.UpdateCheckDue(prefs.LastUpdateCheck, now, menubar.UpdateCheckInterval) {
		return
	}

	client := &http.Client{Timeout: 5 * time.Second}
	tag, err := menubar.FetchLatestReleaseTag(client, menubar.LatestReleaseEndpoint)

	m.prefsMu.Lock()
	m.prefs.LastUpdateCheck = now
	if err == nil {
		m.prefs.LatestTag = tag
	}
	updated := m.prefs
	m.prefsMu.Unlock()
	if saveErr := menubar.SavePrefs(path, updated); saveErr != nil {
		log.Printf("save menubar prefs failed: %v", saveErr)
	}
	if err != nil {
		return
	}
	m.applyUpdateNotice()
}

// openUpdate opens the release page for the available update.
func (m *appMenu) openUpdate() {
	m.updateMu.Lock()
	target := m.updateURL
	m.updateMu.Unlock()
	if target == "" {
		return
	}
	m.clearNotice()
	if err := openPath(target); err != nil {
		m.setNotice(fmt.Sprintf("open release page failed: %v", err))
	}
}

// toggleLaunchAtLogin writes or removes this app's own LaunchAgent. It is
// separate from the daemon's, so toggling it never disables sftpsyncd.
func (m *appMenu) toggleLaunchAtLogin() {
	m.clearNotice()
	home, err := os.UserHomeDir()
	if err != nil {
		m.setNotice(fmt.Sprintf("launch at login failed: %v", err))
		return
	}
	plist := menubar.LaunchAgentPlistPath(home)
	if menubar.LaunchAtLoginEnabled(plist) {
		_ = exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d", os.Getuid()), plist).Run()
		if err := os.Remove(plist); err != nil && !errors.Is(err, os.ErrNotExist) {
			m.setNotice(fmt.Sprintf("disable launch at login failed: %v", err))
		}
	} else if err := installLaunchAgent(plist); err != nil {
		m.setNotice(fmt.Sprintf("enable launch at login failed: %v", err))
	}
	if menubar.LaunchAtLoginEnabled(plist) {
		m.launchAtLoginItem.Check()
	} else {
		m.launchAtLoginItem.Uncheck()
	}
}

func installLaunchAgent(plist string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return err
	}
	return os.WriteFile(plist, []byte(menubar.LaunchAgentPlist(exe)), 0o644)
}

// menuEvent binds one clickable menu row to the action it runs.
type menuEvent struct {
	ch <-chan struct{}
	// resolve samples everything the action depends on at the moment the click
	// arrives. It returns nil when there is nothing to do.
	resolve func() func()
}

// immediate binds a row whose action does not depend on mutable state.
func immediate(ch <-chan struct{}, handle func()) menuEvent {
	return menuEvent{ch: ch, resolve: func() func() { return handle }}
}

// slotAction binds a per-job control row.
//
// The job shown in the slot is sampled here, when the click is received, and
// the resulting action closes over that value. A refresh landing between the
// click and the request therefore cannot redirect the click onto whichever job
// the slot shows next.
func slotAction(ch <-chan struct{}, slot *jobSlot, act func(daemon.JobResponse) func()) menuEvent {
	return menuEvent{ch: ch, resolve: func() func() {
		job, ok := slot.snapshot()
		if !ok {
			return nil
		}
		return act(job)
	}}
}

// menuEvents builds the dispatch table for every clickable row.
//
// This replaces a hand-written select with a case per menu item, which no
// longer scales: ten job slots with four controls each would need forty cases.
func (m *appMenu) menuEvents(r *refresher, client *apiclient.Client, mgr *DaemonManager) []menuEvent {
	events := []menuEvent{
		immediate(m.addItem.ClickedCh, func() { m.add(client, r) }),
		immediate(m.addWizardItem.ClickedCh, m.openWizard),
		immediate(m.dashboardItem.ClickedCh, m.openDashboard),
		immediate(m.prevPageItem.ClickedCh, func() { m.stepPage(-1, r) }),
		immediate(m.nextPageItem.ClickedCh, func() { m.stepPage(1, r) }),
		immediate(m.stopAllItem.ClickedCh, func() { handleStopAll(client, r) }),
		immediate(m.refreshItem.ClickedCh, r.now),
		immediate(m.notificationsItem.ClickedCh, m.toggleNotifications),
		immediate(m.checkUpdatesItem.ClickedCh, m.toggleCheckForUpdates),
		immediate(m.launchAtLoginItem.ClickedCh, m.toggleLaunchAtLogin),
		immediate(m.updateItem.ClickedCh, m.openUpdate),
		immediate(m.quitItem.ClickedCh, func() { m.ui.stop(); systray.Quit() }),
		immediate(m.openLogItem.ClickedCh, m.openLog),
		immediate(m.startDaemonItem.ClickedCh, func() {
			m.clearNotice()
			if err := mgr.EnsureRunning(); err != nil {
				m.setNotice(menubar.ActionFailure("start daemon", err))
			}
			r.now()
		}),
	}

	for i := range m.slots {
		slot := &m.slots[i]
		events = append(events,
			slotAction(slot.pauseBtn.ClickedCh, slot, func(job daemon.JobResponse) func() {
				return func() { m.control(slot, job, "pause", client, r) }
			}),
			slotAction(slot.resumeBtn.ClickedCh, slot, func(job daemon.JobResponse) func() {
				return func() { m.control(slot, job, "resume", client, r) }
			}),
			slotAction(slot.syncBtn.ClickedCh, slot, func(job daemon.JobResponse) func() {
				return func() { m.control(slot, job, "sync", client, r) }
			}),
			slotAction(slot.revealBtn.ClickedCh, slot, func(job daemon.JobResponse) func() {
				return func() { m.revealDestination(slot, job) }
			}),
			slotAction(slot.copyErrBtn.ClickedCh, slot, func(job daemon.JobResponse) func() {
				return func() { m.copyError(slot) }
			}),
			slotAction(slot.removeBtn.ClickedCh, slot, func(job daemon.JobResponse) func() {
				return func() { m.remove(slot, job, client, r) }
			}),
		)
	}
	return events
}

// eventLoop handles menu item clicks. Must run in a goroutine.
//
// Each row's channel is forwarded into one channel by a goroutine of its own,
// which keeps dispatch a single receive instead of one select case per row. The
// forwarder resolves the click's target before queueing it.
func (m *appMenu) eventLoop(r *refresher, client *apiclient.Client, mgr *DaemonManager) {
	clicks := make(chan func())

	for _, e := range m.menuEvents(r, client, mgr) {
		go func(e menuEvent) {
			for range e.ch {
				if act := e.resolve(); act != nil {
					clicks <- act
				}
			}
		}(e)
	}

	// Handlers run in their own goroutine so a slow request never blocks the
	// next click.
	for handle := range clicks {
		go handle()
	}
}

// control runs a non-destructive per-job action on the job the user clicked.
//
// The controls are disabled for the duration of the request and an immediate
// refresh follows, so the slot shows the new state promptly. A failure is shown
// in the job's own section, not only logged.
func (m *appMenu) control(slot *jobSlot, job daemon.JobResponse, action string, client *apiclient.Client, r *refresher) {
	slot.setControlsEnabled(false)
	slot.clearActionError()

	var err error
	switch action {
	case "pause":
		_, err = client.PauseJob(job.ID)
	case "resume":
		_, err = client.ResumeJob(job.ID)
	case "sync":
		_, err = client.SyncJob(job.ID)
	default:
		err = fmt.Errorf("unknown action %q", action)
	}

	if failure := menubar.ActionFailure(action, err); failure != "" {
		slot.setActionError(failure)
	}
	slot.setControlsEnabled(true)
	r.now()
}

// remove runs the destructive per-job action.
func (m *appMenu) remove(slot *jobSlot, job daemon.JobResponse, client *apiclient.Client, r *refresher) {
	slot.setControlsEnabled(false)
	slot.clearActionError()

	if failure := menubar.ActionFailure("remove", client.RemoveJob(job.ID)); failure != "" {
		slot.setActionError(failure)
	}
	slot.setControlsEnabled(true)
	r.now()
}

// add starts a new job from a config file the user picks, and reports a failure
// in the menu instead of only logging it.
func (m *appMenu) add(client *apiclient.Client, r *refresher) {
	path, err := pickConfigFile()
	if err != nil {
		return // user cancelled
	}

	m.clearNotice()
	if _, err := client.AddJob(path); err != nil {
		m.setNotice(menubar.ActionFailure("add job", err))
	}
	r.now()
}

// openLog opens the daemon's log file with the system opener.
func (m *appMenu) openLog() {
	m.clearNotice()
	if err := openPath(daemonLogPath()); err != nil {
		m.setNotice(fmt.Sprintf("open daemon log failed: %v", err))
	}
}

// revealDestination opens a job's destination directory.
//
// The path comes from the daemon's read-only response field, so the app never
// parses the config file itself, and it is passed to the opener as a single
// argument rather than through a shell.
func (m *appMenu) revealDestination(slot *jobSlot, job daemon.JobResponse) {
	destination := menubar.RevealableDestination(job)
	if destination == "" {
		slot.setActionError("reveal destination failed: the daemon reported no local path")
		return
	}

	slot.setControlsEnabled(false)
	slot.clearActionError()
	if err := openPath(destination); err != nil {
		slot.setActionError(fmt.Sprintf("reveal destination failed: %v", err))
	}
	slot.setControlsEnabled(true)
}

// copyError puts a job's error text on the clipboard.
func (m *appMenu) copyError(slot *jobSlot) {
	text := slot.copyableError()
	if text == "" {
		return
	}

	if err := copyToClipboard(text); err != nil {
		slot.setActionError(fmt.Sprintf("copy error failed: %v", err))
	}
}

// openPath reveals a path with the system opener.
//
// The path is passed as an argv entry, so no shell is involved and a path
// containing spaces or shell metacharacters cannot be interpreted as a command.
func openPath(path string) error {
	name, args := menubar.RevealCommand(path)
	return exec.Command(name, args...).Run()
}

// copyToClipboard writes text to the clipboard program's standard input, never
// as an argument and never through a shell.
func copyToClipboard(text string) error {
	name, args := menubar.CopyCommand()
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func handleStopAll(client *apiclient.Client, r *refresher) {
	if err := client.Shutdown(); err != nil {
		// The daemon is already gone; that is what the menu wanted anyway.
		r.now()
		return
	}
	r.now()
}
