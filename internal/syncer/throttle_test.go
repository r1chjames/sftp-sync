package syncer

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRateLimiterUnlimitedPassesImmediately(t *testing.T) {
	if newRateLimiter(0) != nil || newRateLimiter(-1) != nil {
		t.Fatal("non-positive rate must return a nil limiter")
	}

	var nilLimiter *rateLimiter
	start := time.Now()
	if err := nilLimiter.Wait(context.Background(), 1<<20); err != nil {
		t.Fatalf("nil limiter Wait: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("nil limiter waited %v, want immediate", elapsed)
	}

	limiter := newRateLimiter(1024)
	if err := limiter.Wait(context.Background(), 0); err != nil {
		t.Fatalf("zero-byte Wait: %v", err)
	}
}

func TestRateLimiterRespectsRate(t *testing.T) {
	const rate = 200 * 1024 // burst = rate, so 50 KiB costs 250 ms
	l := newRateLimiter(rate)

	start := time.Now()
	if err := l.Wait(context.Background(), rate); err != nil {
		t.Fatalf("consume burst: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Fatalf("initial burst took %v, want immediate", elapsed)
	}

	start = time.Now()
	for i := 0; i < 2; i++ {
		if err := l.Wait(context.Background(), 50*1024); err != nil {
			t.Fatalf("Wait %d: %v", i, err)
		}
	}
	elapsed := time.Since(start)
	// 100 KiB at 200 KiB/s is 500 ms. Allow scheduling tolerance on both sides.
	if elapsed < 350*time.Millisecond || elapsed > time.Second {
		t.Fatalf("throttled 100 KiB in %v, want about 500ms", elapsed)
	}
}

func TestRateLimiterLargeChunkExceedsBurstWithoutDeadlock(t *testing.T) {
	const rate = 4096
	l := newRateLimiter(rate)
	// Burst is raised to 64 KiB for a small rate. A 65 KiB chunk must be split
	// into pieces rather than waiting forever for more than the burst.
	chunk := int64(minThrottleBurst + 1024)

	start := time.Now()
	done := make(chan error, 1)
	go func() {
		done <- l.Wait(context.Background(), chunk)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait deadlocked on a chunk larger than the burst")
	}

	// 1 KiB over the burst at 4 KiB/s is about 250 ms.
	elapsed := time.Since(start)
	if elapsed < 150*time.Millisecond || elapsed > time.Second {
		t.Fatalf("elapsed = %v, want about 250ms", elapsed)
	}
}

func TestRateLimiterCancellationWakesImmediately(t *testing.T) {
	// 1 KiB/s after consuming the burst would wait ~32 seconds, so only
	// cancellation can make this test finish promptly.
	l := newRateLimiter(1024)
	if err := l.Wait(context.Background(), minThrottleBurst); err != nil {
		t.Fatalf("consume burst: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- l.Wait(ctx, 32*1024)
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Wait error = %v, want context.Canceled", err)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("Wait did not wake on cancellation")
	}
}
