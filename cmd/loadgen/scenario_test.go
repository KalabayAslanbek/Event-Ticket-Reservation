package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScenarioRuns(t *testing.T) {
	s := scenario{
		Name: "hot", Kind: "seat", Seats: 50, HotSet: 5, Buyers: 100, Seed: 7,
		Strategies: []string{"atomic", "optimistic"}, Warmup: 1, Repetitions: 2,
	}
	runs := s.runs(config{out: "results/x"})

	want := []struct {
		runID      string
		warmup     bool
		repetition int
		seed       uint64
	}{
		{"hot-atomic-w1", true, 0, 7},
		{"hot-atomic-r1", false, 1, 8},
		{"hot-atomic-r2", false, 2, 9},
		{"hot-optimistic-w1", true, 0, 7},
		{"hot-optimistic-r1", false, 1, 8},
		{"hot-optimistic-r2", false, 2, 9},
	}
	if len(runs) != len(want) {
		t.Fatalf("got %d runs, want %d", len(runs), len(want))
	}
	for i, w := range want {
		r := runs[i]
		if r.runID != w.runID || r.warmup != w.warmup || r.repetition != w.repetition || r.seed != w.seed {
			t.Errorf("run %d: got %s warmup=%v rep=%d seed=%d, want %+v",
				i, r.runID, r.warmup, r.repetition, r.seed, w)
		}
		if r.out != "results/x" || r.hotSet != 5 || r.buyers != 100 {
			t.Errorf("run %d: parameters not copied: %+v", i, r)
		}
	}
}

func TestLoadScenarios(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "b.json", `{"kind": "ga", "capacity": 10, "buyers": 20,
		"strategies": ["atomic"], "repetitions": 1}`)
	writeFile(t, dir, "a.json", `{"name": "seats", "kind": "seat", "seats": 30, "buyers": 20,
		"strategies": ["atomic"], "repetitions": 1}`)

	list, err := loadScenarios(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Files in name order; the name defaults to the file name; the hot set to all seats.
	if len(list) != 2 || list[0].Name != "seats" || list[1].Name != "b" || list[0].HotSet != 30 {
		t.Fatalf("unexpected scenarios: %+v", list)
	}
}

func TestLoadScenarioRejects(t *testing.T) {
	cases := map[string]string{
		"unknown field": `{"kind": "ga", "buyers": 20, "strategies": ["atomic"], "repetitions": 1, "buyer": 5}`,
		"no strategies": `{"kind": "ga", "buyers": 20, "repetitions": 1}`,
		"bad kind":      `{"kind": "vip", "buyers": 20, "strategies": ["atomic"], "repetitions": 1}`,
		"hot set":       `{"kind": "seat", "seats": 10, "hotSet": 11, "buyers": 20, "strategies": ["atomic"], "repetitions": 1}`,
		"repetitions":   `{"kind": "ga", "buyers": 20, "strategies": ["atomic"]}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := writeFile(t, t.TempDir(), "s.json", content)
			if _, err := loadScenarios(path); err == nil {
				t.Error("expected an error")
			}
		})
	}
}
