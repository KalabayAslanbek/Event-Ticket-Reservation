// Command loadgen is the load generator (thesis Section 3.8). It simulates
// the opening of sales: it prepares a run, releases all buyers at the same
// moment, each sending exactly one purchase request, verifies the invariants
// and writes one CSV row per request.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// config holds the parameters of one run.
type config struct {
	baseURL  string
	scenario string
	runID    string
	out      string

	strategy string
	kind     string // "ga" or "seat"
	capacity int    // general-admission capacity
	seats    int    // number of seats of the event
	hotSet   int    // buyers of seats choose among the first hotSet seats
	buyers   int
	seed     uint64 // seeds the choice of seats, so that every strategy gets the same choice
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := parseFlags()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c := newClient(cfg.baseURL, cfg.buyers)
	if err := c.waitReady(ctx, 30*time.Second); err != nil {
		return err
	}
	res, err := runOnce(ctx, c, cfg)
	if err != nil {
		return err
	}
	if err := writeCSV(cfg, res); err != nil {
		return err
	}
	printSummary(os.Stdout, cfg, res)
	if !res.verify.OK {
		return errors.New("verify failed: the strategy broke an invariant")
	}
	return nil
}

func parseFlags() (config, error) {
	var cfg config
	flag.StringVar(&cfg.baseURL, "url", "http://127.0.0.1:8080", "base URL of the ticket service")
	flag.StringVar(&cfg.scenario, "scenario", "adhoc", "scenario name written to the results")
	flag.StringVar(&cfg.runID, "run", "", "run identifier (default: scenario, strategy and start time)")
	flag.StringVar(&cfg.out, "out", "results", "directory for the CSV file")
	flag.StringVar(&cfg.strategy, "strategy", "atomic", "pessimistic, optimistic, repeatable-read, serializable or atomic")
	flag.StringVar(&cfg.kind, "kind", "seat", `"ga" (general admission) or "seat"`)
	flag.IntVar(&cfg.capacity, "capacity", 100, "general-admission capacity")
	flag.IntVar(&cfg.seats, "seats", 500, "number of seats")
	flag.IntVar(&cfg.hotSet, "hot", 0, "size of the hot set of seats (default: all seats)")
	flag.IntVar(&cfg.buyers, "buyers", 1000, "number of buyers, each sends one request")
	flag.Uint64Var(&cfg.seed, "seed", 1, "seed for the choice of seats")
	flag.Parse()

	if cfg.hotSet == 0 {
		cfg.hotSet = cfg.seats
	}
	switch {
	case cfg.kind != "ga" && cfg.kind != "seat":
		return cfg, fmt.Errorf(`-kind must be "ga" or "seat", got %q`, cfg.kind)
	case cfg.buyers < 1:
		return cfg, errors.New("-buyers must be at least 1")
	case cfg.kind == "seat" && (cfg.hotSet < 1 || cfg.hotSet > cfg.seats):
		return cfg, fmt.Errorf("-hot must be between 1 and -seats (%d)", cfg.seats)
	}
	if cfg.runID == "" {
		cfg.runID = fmt.Sprintf("%s-%s-%s", cfg.scenario, cfg.strategy, time.Now().Format("20060102-150405"))
	}
	return cfg, nil
}

type runResult struct {
	purchases []purchase
	release   time.Time     // the moment all buyers were released
	duration  time.Duration // from the release to the last answer
	verify    verifyResponse
}

// runOnce performs one run (thesis Figure 3.7): prepare, release all buyers,
// wait for all answers, verify.
func runOnce(ctx context.Context, c *client, cfg config) (runResult, error) {
	var res runResult
	prep, err := c.prepare(ctx, prepareRequest{
		Strategy:   cfg.strategy,
		GACapacity: cfg.capacity,
		SeatCount:  cfg.seats,
		UserCount:  cfg.buyers,
	})
	if err != nil {
		return res, err
	}

	// Every buyer's request path is decided before the start, so the
	// measured part contains nothing but the requests.
	paths := make([]string, cfg.buyers)
	targets := make([]int64, cfg.buyers)
	rnd := rand.New(rand.NewPCG(cfg.seed, 0))
	for i := range paths {
		if cfg.kind == "ga" {
			targets[i] = prep.EventID
			paths[i] = fmt.Sprintf("/events/%d/ga-tickets", prep.EventID)
		} else {
			targets[i] = prep.SeatIDs[rnd.IntN(cfg.hotSet)]
			paths[i] = fmt.Sprintf("/seats/%d/purchase", targets[i])
		}
	}

	// One open connection per buyer, so that connection setup is not measured.
	conns, err := c.warmUp(ctx, cfg.buyers, fmt.Sprintf("/events/%d", prep.EventID))
	if err != nil {
		return res, err
	}
	if conns < cfg.buyers {
		fmt.Fprintf(os.Stderr, "loadgen: warning: only %d of %d connections opened before the release\n", conns, cfg.buyers)
	}

	res.purchases = make([]purchase, cfg.buyers)
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for i := range cfg.buyers {
		ready.Add(1)
		done.Go(func() {
			ready.Done()
			<-start
			p := c.buy(ctx, paths[i], prep.UserIDs[i])
			p.Buyer, p.TargetID = i, targets[i]
			res.purchases[i] = p
		})
	}
	ready.Wait()
	res.release = time.Now()
	close(start)
	done.Wait()

	last := res.release
	for _, p := range res.purchases {
		if end := p.Start.Add(p.Latency); end.After(last) {
			last = end
		}
	}
	res.duration = last.Sub(res.release)

	if err := ctx.Err(); err != nil {
		return res, err
	}
	res.verify, err = c.verify(ctx)
	return res, err
}

func csvPath(cfg config) string {
	return filepath.Join(cfg.out, cfg.runID+".csv")
}

// percentile returns the nearest-rank percentile q (0..100) of sorted values.
func percentile(sorted []time.Duration, q float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(q/100*float64(len(sorted))+0.999999) - 1
	return sorted[max(0, min(rank, len(sorted)-1))]
}

func latencies(purchases []purchase) []time.Duration {
	l := make([]time.Duration, len(purchases))
	for i, p := range purchases {
		l[i] = p.Latency
	}
	slices.Sort(l)
	return l
}
