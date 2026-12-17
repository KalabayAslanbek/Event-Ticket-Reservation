// Command loadgen is the load generator (thesis Section 3.8). It simulates
// the opening of sales: it prepares a run, releases all buyers at the same
// moment, each sending exactly one purchase request, verifies the invariants
// and writes one CSV row per request and a JSON summary per run. It performs
// either one run given by flags, or all runs of the scenario files.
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
	baseURL    string
	scenario   string
	runID      string
	out        string
	warmup     bool // results are discarded
	repetition int  // 1..n for measured runs of a scenario, 0 for a single run given by flags

	strategy string
	kind     string // "ga" or "seat"
	capacity int    // general-admission capacity
	seats    int    // number of seats of the event
	hotSet   int    // buyers of seats choose among the first hotSet seats
	buyers   int
	seed     uint64 // seeds the choice of seats, so that every strategy gets the same choice
}

func (cfg config) validate() error {
	switch {
	case cfg.kind != "ga" && cfg.kind != "seat":
		return fmt.Errorf(`kind must be "ga" or "seat", got %q`, cfg.kind)
	case cfg.buyers < 1:
		return errors.New("buyers must be at least 1")
	case cfg.kind == "seat" && (cfg.hotSet < 1 || cfg.hotSet > cfg.seats):
		return fmt.Errorf("hot set must be between 1 and the number of seats (%d)", cfg.seats)
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
}

func run() error {
	runs, err := parseFlags()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	single := len(runs) == 1 && runs[0].repetition == 0
	if !single {
		fmt.Printf("%d runs, results in %s\n", len(runs), runs[0].out)
	}
	failed := 0
	var c *client
	for i, cfg := range runs {
		// A new client when the number of buyers changes, so that it keeps
		// one idle connection per buyer.
		if i == 0 || cfg.buyers != runs[i-1].buyers {
			if c != nil {
				c.http.CloseIdleConnections()
			}
			c = newClient(cfg.baseURL, cfg.buyers)
			if err := c.waitReady(ctx, 30*time.Second); err != nil {
				return err
			}
		}
		res, err := runOnce(ctx, c, cfg)
		if err != nil {
			return fmt.Errorf("run %s: %w", cfg.runID, err)
		}
		sum := summarize(cfg, res)
		if !sum.VerifyOK {
			failed++
		}
		if !cfg.warmup {
			if err := writeCSV(cfg, res); err != nil {
				return err
			}
			if err := writeSummary(cfg, sum); err != nil {
				return err
			}
		}
		if single {
			printSummary(os.Stdout, cfg, sum)
		} else {
			printLine(os.Stdout, i+1, len(runs), cfg, sum)
		}
	}
	if failed > 0 {
		return fmt.Errorf("verify failed in %d runs: a strategy broke an invariant", failed)
	}
	return nil
}

// parseFlags returns the runs to perform: all runs of the scenario files if
// -scenarios is given, otherwise one run described by the other flags.
func parseFlags() ([]config, error) {
	var cfg config
	var scenarios, experiment string
	flag.StringVar(&cfg.baseURL, "url", "http://127.0.0.1:8080", "base URL of the ticket service")
	flag.StringVar(&cfg.out, "out", "results", "directory for the results")
	flag.StringVar(&scenarios, "scenarios", "", "scenario file, or directory of *.json scenario files")
	flag.StringVar(&experiment, "experiment", "", "with -scenarios: subdirectory of -out for the results (default: start time)")
	flag.StringVar(&cfg.scenario, "scenario", "adhoc", "scenario name written to the results")
	flag.StringVar(&cfg.runID, "run", "", "run identifier (default: scenario, strategy and start time)")
	flag.StringVar(&cfg.strategy, "strategy", "atomic", "pessimistic, optimistic, repeatable-read, serializable or atomic")
	flag.StringVar(&cfg.kind, "kind", "seat", `"ga" (general admission) or "seat"`)
	flag.IntVar(&cfg.capacity, "capacity", 100, "general-admission capacity")
	flag.IntVar(&cfg.seats, "seats", 500, "number of seats")
	flag.IntVar(&cfg.hotSet, "hot", 0, "size of the hot set of seats (default: all seats)")
	flag.IntVar(&cfg.buyers, "buyers", 1000, "number of buyers, each sends one request")
	flag.Uint64Var(&cfg.seed, "seed", 1, "seed for the choice of seats")
	flag.Parse()

	if scenarios != "" {
		// The scenario files describe the runs completely; a flag of a single
		// run next to them would be silently ignored, so it is an error.
		var conflict []string
		flag.Visit(func(f *flag.Flag) {
			if !slices.Contains([]string{"url", "out", "scenarios", "experiment"}, f.Name) {
				conflict = append(conflict, "-"+f.Name)
			}
		})
		if len(conflict) > 0 {
			return nil, fmt.Errorf("%v cannot be combined with -scenarios", conflict)
		}
		list, err := loadScenarios(scenarios)
		if err != nil {
			return nil, err
		}
		if experiment == "" {
			experiment = time.Now().Format("20060102-150405")
		}
		cfg.out = filepath.Join(cfg.out, experiment)
		var runs []config
		for _, s := range list {
			runs = append(runs, s.runs(cfg)...)
		}
		return runs, nil
	}

	if cfg.hotSet == 0 {
		cfg.hotSet = cfg.seats
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if cfg.runID == "" {
		cfg.runID = fmt.Sprintf("%s-%s-%s", cfg.scenario, cfg.strategy, time.Now().Format("20060102-150405"))
	}
	return []config{cfg}, nil
}

type runResult struct {
	poolSize  int32 // database connections of the service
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
	res.poolSize = prep.PoolSize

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

func resultPath(cfg config, ext string) string {
	return filepath.Join(cfg.out, cfg.runID+ext)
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
