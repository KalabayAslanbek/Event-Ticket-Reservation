package main

import (
	"encoding/csv"
	"encoding/json"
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
	f, err := os.Create(resultPath(cfg, ".csv"))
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

// runSummary is the JSON summary of one run, written next to its CSV file.
// Times are in microseconds, like in the CSV file.
type runSummary struct {
	RunID      string `json:"runId"`
	Scenario   string `json:"scenario"`
	Strategy   string `json:"strategy"`
	Kind       string `json:"kind"`
	Repetition int    `json:"repetition"`
	Buyers     int    `json:"buyers"`
	Capacity   int    `json:"capacity"`
	Seats      int    `json:"seats"`
	HotSet     int    `json:"hotSet"`
	Seed       uint64 `json:"seed"`
	PoolSize   int32  `json:"poolSize"`

	Release    time.Time `json:"release"`
	DurationUS int64     `json:"durationUs"` // from the release to the last answer
	Throughput float64   `json:"throughput"` // requests per second

	Success int `json:"success"`
	SoldOut int `json:"soldOut"`
	GaveUp  int `json:"gaveUp"`
	Errors  int `json:"errors"` // requests without an outcome (status 500, timeout, ...)

	AttemptsTotal int     `json:"attemptsTotal"`
	AttemptsMean  float64 `json:"attemptsMean"`
	AttemptsMax   int     `json:"attemptsMax"`

	LatencyP50US int64       `json:"latencyP50Us"`
	LatencyP95US int64       `json:"latencyP95Us"`
	LatencyP99US int64       `json:"latencyP99Us"`
	LatencyMaxUS int64       `json:"latencyMaxUs"`
	NewConns     int         `json:"newConnections"` // requests that had to open a connection
	VerifyOK     bool        `json:"verifyOk"`
	Violations   []violation `json:"violations"`
}

type violation struct {
	Invariant string `json:"invariant"`
	Detail    string `json:"detail"`
}

func summarize(cfg config, res runResult) runSummary {
	s := runSummary{
		RunID: cfg.runID, Scenario: cfg.scenario, Strategy: cfg.strategy, Kind: cfg.kind,
		Repetition: cfg.repetition, Buyers: cfg.buyers, Capacity: cfg.capacity,
		Seats: cfg.seats, HotSet: cfg.hotSet, Seed: cfg.seed, PoolSize: res.poolSize,
		Release:    res.release.UTC(),
		DurationUS: res.duration.Microseconds(),
		Throughput: float64(len(res.purchases)) / res.duration.Seconds(),
		VerifyOK:   res.verify.OK,
		Violations: []violation{},
	}
	for _, p := range res.purchases {
		switch {
		case p.Err != "" && p.Outcome == "":
			s.Errors++
		case p.Outcome == "SUCCESS":
			s.Success++
		case p.Outcome == "SOLD_OUT":
			s.SoldOut++
		case p.Outcome == "GAVE_UP":
			s.GaveUp++
		}
		s.AttemptsTotal += p.Attempts
		s.AttemptsMax = max(s.AttemptsMax, p.Attempts)
		if !p.Reused {
			s.NewConns++
		}
	}
	s.AttemptsMean = float64(s.AttemptsTotal) / float64(len(res.purchases))
	lat := latencies(res.purchases)
	s.LatencyP50US = percentile(lat, 50).Microseconds()
	s.LatencyP95US = percentile(lat, 95).Microseconds()
	s.LatencyP99US = percentile(lat, 99).Microseconds()
	s.LatencyMaxUS = percentile(lat, 100).Microseconds()
	for _, v := range res.verify.Violations {
		s.Violations = append(s.Violations, violation{v.Invariant, v.Detail})
	}
	return s
}

func writeSummary(cfg config, s runSummary) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(resultPath(cfg, ".json"), append(data, '\n'), 0o644)
}

func us(v int64) time.Duration { return time.Duration(v) * time.Microsecond }

// printSummary prints the result of a single run given by flags.
func printSummary(w io.Writer, cfg config, s runSummary) {
	fmt.Fprintf(w, "run        %s\n", cfg.runID)
	fmt.Fprintf(w, "scenario   %s: strategy %s, kind %s, buyers %d, capacity %d, seats %d, hot set %d, pool %d\n",
		cfg.scenario, cfg.strategy, cfg.kind, cfg.buyers, cfg.capacity, cfg.seats, cfg.hotSet, s.PoolSize)
	fmt.Fprintf(w, "outcomes   SUCCESS %d, SOLD_OUT %d, GAVE_UP %d, errors %d\n",
		s.Success, s.SoldOut, s.GaveUp, s.Errors)
	fmt.Fprintf(w, "attempts   mean %.2f, max %d\n", s.AttemptsMean, s.AttemptsMax)
	fmt.Fprintf(w, "latency    p50 %v, p95 %v, p99 %v, max %v\n",
		us(s.LatencyP50US), us(s.LatencyP95US), us(s.LatencyP99US), us(s.LatencyMaxUS))
	fmt.Fprintf(w, "duration   %v, throughput %.0f requests/s\n", us(s.DurationUS), s.Throughput)
	fmt.Fprintf(w, "client     %d of %d requests opened a new connection\n", s.NewConns, cfg.buyers)
	if s.VerifyOK {
		fmt.Fprintln(w, "verify     ok")
	} else {
		fmt.Fprintf(w, "verify     FAILED: %d violations\n", len(s.Violations))
		for _, v := range s.Violations {
			fmt.Fprintf(w, "           %s: %s\n", v.Invariant, v.Detail)
		}
	}
	fmt.Fprintf(w, "results    %s, %s\n", resultPath(cfg, ".csv"), resultPath(cfg, ".json"))
}

// printLine prints one line per run of the scenario files.
func printLine(w io.Writer, i, n int, cfg config, s runSummary) {
	verify := "ok"
	if !s.VerifyOK {
		verify = fmt.Sprintf("FAILED (%d violations)", len(s.Violations))
	}
	warmup := ""
	if cfg.warmup {
		warmup = " (warm-up, discarded)"
	}
	fmt.Fprintf(w, "[%d/%d] %s%s: SUCCESS %d, SOLD_OUT %d, GAVE_UP %d, errors %d, attempts %.2f, p50 %v, p99 %v, %.0f req/s, new conns %d, verify %s\n",
		i, n, cfg.runID, warmup, s.Success, s.SoldOut, s.GaveUp, s.Errors, s.AttemptsMean,
		us(s.LatencyP50US), us(s.LatencyP99US), s.Throughput, s.NewConns, verify)
}
