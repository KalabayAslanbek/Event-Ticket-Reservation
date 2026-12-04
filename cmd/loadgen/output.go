package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"
)

var csvHeader = []string{
	"run_id", "scenario", "strategy", "kind", "buyer", "user_id", "target_id",
	"start", "offset_us", "latency_us", "status", "outcome", "attempts", "conn_reused", "error",
}

// writeCSV writes one row per request. start is the absolute time the request
// was sent; offset_us is the same moment relative to the release of the buyers.
func writeCSV(cfg config, res runResult) error {
	if err := os.MkdirAll(cfg.out, 0o755); err != nil {
		return err
	}
	f, err := os.Create(csvPath(cfg))
	if err != nil {
		return err
	}
	defer f.Close()

	w := csv.NewWriter(f)
	w.Write(csvHeader)
	for _, p := range res.purchases {
		w.Write([]string{
			cfg.runID, cfg.scenario, cfg.strategy, cfg.kind,
			strconv.Itoa(p.Buyer), strconv.FormatInt(p.UserID, 10), strconv.FormatInt(p.TargetID, 10),
			p.Start.UTC().Format(time.RFC3339Nano),
			strconv.FormatInt(p.Start.Sub(res.release).Microseconds(), 10),
			strconv.FormatInt(p.Latency.Microseconds(), 10),
			strconv.Itoa(p.Status), p.Outcome, strconv.Itoa(p.Attempts),
			strconv.FormatBool(p.Reused), p.Err,
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return f.Close()
}

func printSummary(w io.Writer, cfg config, res runResult) {
	outcomes := map[string]int{}
	attempts, maxAttempts, newConns, errs := 0, 0, 0, 0
	for _, p := range res.purchases {
		if p.Err != "" && p.Outcome == "" {
			errs++
		} else {
			outcomes[p.Outcome]++
		}
		attempts += p.Attempts
		maxAttempts = max(maxAttempts, p.Attempts)
		if !p.Reused {
			newConns++
		}
	}
	n := len(res.purchases)
	lat := latencies(res.purchases)

	fmt.Fprintf(w, "run        %s\n", cfg.runID)
	fmt.Fprintf(w, "scenario   %s: strategy %s, kind %s, buyers %d, capacity %d, seats %d, hot set %d\n",
		cfg.scenario, cfg.strategy, cfg.kind, cfg.buyers, cfg.capacity, cfg.seats, cfg.hotSet)
	fmt.Fprintf(w, "outcomes   SUCCESS %d, SOLD_OUT %d, GAVE_UP %d, errors %d\n",
		outcomes["SUCCESS"], outcomes["SOLD_OUT"], outcomes["GAVE_UP"], errs)
	fmt.Fprintf(w, "attempts   mean %.2f, max %d\n", float64(attempts)/float64(n), maxAttempts)
	fmt.Fprintf(w, "latency    p50 %v, p95 %v, p99 %v, max %v\n",
		percentile(lat, 50).Round(time.Microsecond), percentile(lat, 95).Round(time.Microsecond),
		percentile(lat, 99).Round(time.Microsecond), percentile(lat, 100).Round(time.Microsecond))
	fmt.Fprintf(w, "duration   %v, throughput %.0f requests/s\n",
		res.duration.Round(time.Microsecond), float64(n)/res.duration.Seconds())
	fmt.Fprintf(w, "client     %d of %d requests opened a new connection\n", newConns, n)
	if res.verify.OK {
		fmt.Fprintln(w, "verify     ok")
	} else {
		fmt.Fprintf(w, "verify     FAILED: %d violations\n", len(res.verify.Violations))
		for _, v := range res.verify.Violations {
			fmt.Fprintf(w, "           %s: %s\n", v.Invariant, v.Detail)
		}
	}
	fmt.Fprintf(w, "results    %s\n", csvPath(cfg))
}
