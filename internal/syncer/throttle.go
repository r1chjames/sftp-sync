package syncer

import (
	"context"
	"sync"
	"time"
)

// minThrottleBurst keeps one SFTP read chunk (typically 32 KiB, or up to
// 256 KiB on a fast link) from requiring a huge wait for a tiny rate. Any
// chunk larger than the burst is split into burst-sized pieces by Wait, so a
// single progress callback can never deadlock against the limiter.
const minThrottleBurst = 64 * 1024

// rateLimiter is a stdlib token bucket shared by every download worker of one
// job. It reserves capacity under a mutex and waits without holding the lock,
// so concurrent workers stay near the combined rate and cancellation wakes a
// waiting worker immediately.
type rateLimiter struct {
	rate  float64 // bytes per second
	burst int64   // maximum reserve in one piece

	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func newRateLimiter(bytesPerSec int64) *rateLimiter {
	if bytesPerSec <= 0 {
		return nil
	}
	burst := bytesPerSec
	if burst < minThrottleBurst {
		burst = minThrottleBurst
	}
	return &rateLimiter{
		rate:   float64(bytesPerSec),
		burst:  burst,
		tokens: float64(burst),
	}
}

// Wait reserves n bytes of capacity and blocks until they may be transferred.
// A nil limiter or n <= 0 means unlimited. Cancellation is checked before each
// wait and interrupts a timer immediately.
func (l *rateLimiter) Wait(ctx context.Context, n int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l == nil || l.rate <= 0 || n <= 0 {
		return nil
	}

	for n > 0 {
		chunk := n
		if chunk > l.burst {
			chunk = l.burst
		}
		n -= chunk

		delay := l.reserve(chunk, time.Now())
		if delay <= 0 {
			continue
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

// reserve deducts chunk from the bucket and returns how long the caller must
// wait before that many bytes have been produced. A negative balance is a
// reservation in the future: later callers see it and wait proportionally, so
// the aggregate rate across workers is bounded.
func (l *rateLimiter) reserve(chunk int64, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.last.IsZero() {
		l.last = now
	} else if elapsed := now.Sub(l.last); elapsed > 0 {
		l.tokens += elapsed.Seconds() * l.rate
		if l.tokens > float64(l.burst) {
			l.tokens = float64(l.burst)
		}
		l.last = now
	}

	l.tokens -= float64(chunk)
	if l.tokens >= 0 {
		return 0
	}
	return time.Duration(-l.tokens / l.rate * float64(time.Second))
}
