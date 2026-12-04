package strategy

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/db"
	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/dbtest"
)

func TestRetryDelayBounds(t *testing.T) {
	p := RetryPolicy{MaxAttempts: 10, BaseDelay: time.Millisecond, MaxDelay: 100 * time.Millisecond}
	wantBounds := []time.Duration{1, 2, 4, 8, 16, 32, 64, 100, 100, 100} // in milliseconds

	// A source that always returns its maximum shows the upper bounds.
	largest := func(n int64) int64 { return n - 1 }
	for i, want := range wantBounds {
		if got := p.delay(i+1, largest); got != want*time.Millisecond {
			t.Errorf("attempt %d: upper bound %v, want %v", i+1, got, want*time.Millisecond)
		}
	}

	// A seeded source gives the same sequence in every run.
	rnd := rand.New(rand.NewPCG(1, 2))
	for range 1000 {
		for i, bound := range wantBounds {
			if got := p.delay(i+1, rnd.Int64N); got < 0 || got > bound*time.Millisecond {
				t.Fatalf("attempt %d: delay %v outside [0, %v]", i+1, got, bound*time.Millisecond)
			}
		}
	}
}

func TestRetryWaitStopsOnCancel(t *testing.T) {
	p := RetryPolicy{MaxAttempts: 2, BaseDelay: time.Hour, MaxDelay: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	// The random delay may be 0 with probability 1/3.6e12, which is ignored.
	if err := p.Wait(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("Wait returned %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Wait took %v after cancellation", elapsed)
	}
}

// TestOptimisticGivesUp lets 100 buyers compete for general admission with
// only two attempts each: many of them lose the version check twice and must
// end with GAVE_UP after exactly two attempts.
func TestOptimisticGivesUp(t *testing.T) {
	pool := dbtest.Pool(t, 20)
	ctx := t.Context()
	if err := db.Reset(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const buyers = 100
	seeded, err := db.Seed(ctx, pool, db.SeedParams{GACapacity: buyers, UserCount: buyers})
	if err != nil {
		t.Fatal(err)
	}

	st := &Optimistic{pool: pool, retry: RetryPolicy{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}}
	results := make([]Result, buyers)
	errs := make([]error, buyers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range buyers {
		wg.Go(func() {
			<-start
			results[i], errs[i] = st.BuyGA(ctx, seeded.EventID, seeded.UserIDs[i])
		})
	}
	close(start)
	wg.Wait()

	gaveUp := 0
	for i, res := range results {
		if errs[i] != nil {
			t.Fatalf("buyer %d: %v", i, errs[i])
		}
		if res.Attempts < 1 || res.Attempts > 2 {
			t.Errorf("buyer %d: %d attempts, max 2", i, res.Attempts)
		}
		if res.Outcome == GaveUp {
			gaveUp++
			if res.Attempts != 2 {
				t.Errorf("buyer %d: GAVE_UP after %d attempts, want 2", i, res.Attempts)
			}
		}
	}
	if gaveUp == 0 {
		t.Error("no buyer gave up; the test did not exercise the limit")
	}
	t.Logf("%d of %d buyers gave up", gaveUp, buyers)
}
