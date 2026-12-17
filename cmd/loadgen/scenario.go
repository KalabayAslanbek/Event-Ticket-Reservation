package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// scenario is one file in scenarios/: the parameters of a run, the strategies
// it compares and how many times each strategy is run.
type scenario struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"`
	Capacity    int      `json:"capacity"`
	Seats       int      `json:"seats"`
	HotSet      int      `json:"hotSet"`
	Buyers      int      `json:"buyers"`
	Seed        uint64   `json:"seed"`
	Strategies  []string `json:"strategies"`
	Warmup      int      `json:"warmup"`      // runs whose results are discarded
	Repetitions int      `json:"repetitions"` // measured runs
}

// loadScenarios reads one scenario file, or every *.json file of a directory
// in name order.
func loadScenarios(path string) ([]scenario, error) {
	files := []string{path}
	if info, err := os.Stat(path); err != nil {
		return nil, err
	} else if info.IsDir() {
		if files, err = filepath.Glob(filepath.Join(path, "*.json")); err != nil {
			return nil, err
		}
		if len(files) == 0 {
			return nil, fmt.Errorf("no *.json files in %s", path)
		}
	}

	var scenarios []scenario
	names := map[string]bool{}
	for _, file := range files {
		s, err := readScenario(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if names[s.Name] {
			return nil, fmt.Errorf("%s: duplicate scenario name %q", file, s.Name)
		}
		names[s.Name] = true
		scenarios = append(scenarios, s)
	}
	return scenarios, nil
}

func readScenario(file string) (scenario, error) {
	var s scenario
	data, err := os.ReadFile(file)
	if err != nil {
		return s, err
	}
	// Unknown fields are rejected, so that a typo does not silently fall back to a default.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, err
	}
	if s.Name == "" {
		s.Name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	}
	if s.HotSet == 0 {
		s.HotSet = s.Seats
	}
	switch {
	case len(s.Strategies) == 0:
		return s, fmt.Errorf("no strategies")
	case s.Warmup < 0 || s.Repetitions < 1:
		return s, fmt.Errorf("warmup must be at least 0 and repetitions at least 1")
	}
	for _, cfg := range s.runs(config{}) {
		if err := cfg.validate(); err != nil {
			return s, err
		}
	}
	return s, nil
}

// runs returns the runs of the scenario in the order they are performed: for
// every strategy first the warm-up runs, then the measured ones. The k-th run
// of every strategy (warm-up runs included) uses seed Seed+k-1, so that all
// strategies get the same choice of seats in the same run, while the runs of
// one strategy differ from each other.
func (s scenario) runs(base config) []config {
	var runs []config
	for _, st := range s.Strategies {
		for k := range s.Warmup + s.Repetitions {
			r := k + 1 - s.Warmup // repetition: 1..Repetitions, warm-up runs are <= 0
			cfg := base
			cfg.scenario = s.Name
			cfg.strategy = st
			cfg.kind = s.Kind
			cfg.capacity = s.Capacity
			cfg.seats = s.Seats
			cfg.hotSet = s.HotSet
			cfg.buyers = s.Buyers
			cfg.seed = s.Seed + uint64(k)
			cfg.warmup = r < 1
			cfg.repetition = r
			if cfg.warmup {
				cfg.runID = fmt.Sprintf("%s-%s-w%d", s.Name, st, k+1)
			} else {
				cfg.runID = fmt.Sprintf("%s-%s-r%d", s.Name, st, r)
			}
			runs = append(runs, cfg)
		}
	}
	return runs
}
