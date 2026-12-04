package strategy_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/db"
	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/dbtest"
	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/strategy"
)

// strategies are the strategies under test. Adding a strategy to the harness
// means adding one line here.
var strategies = []struct {
	name    string
	retries bool // may take more than one attempt and answer GAVE_UP
}{
	{"pessimistic", false},
	{"optimistic", true},
	{"repeatable-read", true},
	{"serializable", true},
	{"atomic", false},
}

const (
	poolSize = 20  // the default POOL_SIZE of the service
	buyers   = 200 // concurrent purchases per scenario, each by a different user
	timeout  = 30 * time.Second
)

// scenario is one kind of opening of sales. Every buyer competes for one
// target (the event for general admission, a seat for seated tickets) that can
// be sold at most capacity times.
type scenario struct {
	name     string
	seed     db.SeedParams
	capacity int
	target   func(s db.Seeded, buyer int) int64
	// buy is a method expression: strategy.Strategy.BuyGA is the method BuyGA
	// as a function whose first argument is the receiver.
	buy func(st strategy.Strategy, ctx context.Context, targetID, userID int64) (strategy.Result, error)
}

const hotSeats = 10

var scenarios = []scenario{
	{
		name:     "general admission",
		seed:     db.SeedParams{GACapacity: 50, UserCount: buyers},
		capacity: 50,
		target:   func(s db.Seeded, _ int) int64 { return s.EventID },
		buy:      strategy.Strategy.BuyGA,
	},
	{
		// buyers/hotSeats buyers compete for every seat.
		name:     "seat hot set",
		seed:     db.SeedParams{SeatCount: hotSeats, UserCount: buyers},
		capacity: 1,
		target:   func(s db.Seeded, buyer int) int64 { return s.SeatIDs[buyer%len(s.SeatIDs)] },
		buy:      strategy.Strategy.BuySeat,
	},
}

func TestStrategiesUnderContention(t *testing.T) {
	pool := dbtest.Pool(t, poolSize)
	for _, sp := range strategies {
		for _, sc := range scenarios {
			t.Run(sp.name+"/"+sc.name, func(t *testing.T) {
				st, err := strategy.New(sp.name, pool)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range runScenario(t, pool, st, sc, sp.retries) {
					t.Error(p)
				}
			})
		}
	}
}

// TestHarnessDetectsLostUpdates runs the harness with the naive negative
// control. If the harness found no problem here, a passing strategy
// would prove nothing.
func TestHarnessDetectsLostUpdates(t *testing.T) {
	pool := dbtest.Pool(t, poolSize)
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			problems := runScenario(t, pool, &naive{pool: pool}, sc, false)
			if len(problems) == 0 {
				t.Fatal("the naive read-then-write passed the harness; the harness does not detect anomalies")
			}
			for _, p := range problems {
				t.Log("detected:", p)
			}
		})
	}
}

// purchase is the answer to one buyer.
type purchase struct {
	target int64
	res    strategy.Result
	err    error
}

// runScenario prepares fresh data, lets all buyers purchase at the same moment
// and returns every deviation from the expected result.
func runScenario(t *testing.T, pool *pgxpool.Pool, st strategy.Strategy, sc scenario, retries bool) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()

	if err := db.Reset(ctx, pool); err != nil {
		t.Fatal(err)
	}
	seeded, err := db.Seed(ctx, pool, sc.seed)
	if err != nil {
		t.Fatal(err)
	}

	purchases := make([]purchase, buyers)
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for i := range buyers {
		ready.Add(1)
		done.Go(func() {
			target := sc.target(seeded, i)
			ready.Done()
			<-start // blocks until start is closed
			res, err := sc.buy(st, ctx, target, seeded.UserIDs[i])
			// Every goroutine writes only its own element, so no lock is needed.
			purchases[i] = purchase{target: target, res: res, err: err}
		})
	}
	ready.Wait()
	close(start) // releases all buyers at once
	done.Wait()

	t.Log(summarize(purchases))
	problems := checkPurchases(purchases, sc.capacity, retries)

	ticketIDs, err := ticketIDs(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	var reported []int64
	for _, p := range purchases {
		if p.err == nil && p.res.Outcome == strategy.Success {
			reported = append(reported, p.res.TicketID)
		}
	}
	slices.Sort(reported)
	if !slices.Equal(ticketIDs, reported) {
		problems = append(problems, fmt.Sprintf(
			"the database holds %d tickets, the buyers were told about %d", len(ticketIDs), len(reported)))
	}

	violations, err := db.Verify(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range violations {
		problems = append(problems, fmt.Sprintf("invariant %s: %s", v.Invariant, v.Detail))
	}
	return problems
}

// checkPurchases compares the answers with what any correct strategy must
// produce. Per target, successes never exceed the capacity; a SOLD_OUT answer
// means that the capacity was reached; without GAVE_UP the number of
// successes is exactly min(buyers, capacity).
func checkPurchases(purchases []purchase, capacity int, retries bool) []string {
	type tally struct{ buyers, success, soldOut, gaveUp int }
	tallies := map[int64]*tally{}
	var problems []string

	for i, p := range purchases {
		tl := tallies[p.target]
		if tl == nil {
			tl = &tally{}
			tallies[p.target] = tl
		}
		tl.buyers++
		if p.err != nil {
			problems = append(problems, fmt.Sprintf("buyer %d: error: %v", i, p.err))
			continue
		}
		switch p.res.Outcome {
		case strategy.Success:
			tl.success++
		case strategy.SoldOut:
			tl.soldOut++
		case strategy.GaveUp:
			tl.gaveUp++
		}
		if (p.res.Outcome == strategy.Success) != (p.res.TicketID != 0) {
			problems = append(problems, fmt.Sprintf("buyer %d: outcome %s with ticket id %d", i, p.res.Outcome, p.res.TicketID))
		}
		if p.res.Attempts < 1 || (!retries && p.res.Attempts != 1) {
			problems = append(problems, fmt.Sprintf("buyer %d: %d attempts", i, p.res.Attempts))
		}
	}

	for target, tl := range tallies {
		switch {
		case tl.success > capacity:
			problems = append(problems, fmt.Sprintf("target %d: oversold, %d successes for capacity %d", target, tl.success, capacity))
		case tl.soldOut > 0 && tl.success < capacity:
			problems = append(problems, fmt.Sprintf("target %d: SOLD_OUT answered after only %d of %d sold", target, tl.success, capacity))
		case tl.gaveUp == 0 && tl.success != min(tl.buyers, capacity):
			problems = append(problems, fmt.Sprintf("target %d: %d successes for %d buyers, capacity %d", target, tl.success, tl.buyers, capacity))
		}
		if !retries && tl.gaveUp > 0 {
			problems = append(problems, fmt.Sprintf("target %d: %d GAVE_UP from a strategy that does not retry", target, tl.gaveUp))
		}
	}
	slices.Sort(problems) // map iteration order is random
	return problems
}

// summarize counts the outcomes and attempts, shown with go test -v.
func summarize(purchases []purchase) string {
	outcomes := map[strategy.Outcome]int{}
	attempts, maxAttempts := 0, 0
	for _, p := range purchases {
		outcomes[p.res.Outcome]++
		attempts += p.res.Attempts
		maxAttempts = max(maxAttempts, p.res.Attempts)
	}
	return fmt.Sprintf("SUCCESS %d, SOLD_OUT %d, GAVE_UP %d; attempts mean %.2f, max %d",
		outcomes[strategy.Success], outcomes[strategy.SoldOut], outcomes[strategy.GaveUp],
		float64(attempts)/float64(len(purchases)), maxAttempts)
}

func ticketIDs(ctx context.Context, pool *pgxpool.Pool) ([]int64, error) {
	rows, err := pool.Query(ctx, `SELECT id FROM tickets ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
