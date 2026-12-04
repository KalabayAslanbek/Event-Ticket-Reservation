package db_test

import (
	"context"
	"testing"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/db"
	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/dbtest"
)

func TestResetAndSeed(t *testing.T) {
	pool := dbtest.Pool(t, 4)
	ctx := context.Background()
	params := db.SeedParams{GACapacity: 100, SeatCount: 500, UserCount: 1000}

	// Twice, to check that a second run starts from the same state as the first.
	for run := 1; run <= 2; run++ {
		if err := db.Reset(ctx, pool); err != nil {
			t.Fatal(err)
		}
		s, err := db.Seed(ctx, pool, params)
		if err != nil {
			t.Fatal(err)
		}

		if s.EventID != 1 {
			t.Errorf("run %d: event id = %d, want 1", run, s.EventID)
		}
		checkConsecutiveIDs(t, "seat", s.SeatIDs, params.SeatCount)
		checkConsecutiveIDs(t, "user", s.UserIDs, params.UserCount)

		var capacity, sold, free, tickets int
		err = pool.QueryRow(ctx, `
			SELECT e.ga_capacity, e.ga_sold,
			       (SELECT count(*) FROM seats WHERE event_id = e.id AND status = 'FREE'),
			       (SELECT count(*) FROM tickets)
			FROM events e`).Scan(&capacity, &sold, &free, &tickets)
		if err != nil {
			t.Fatal(err)
		}
		if capacity != params.GACapacity || sold != 0 || free != params.SeatCount || tickets != 0 {
			t.Errorf("run %d: capacity=%d sold=%d free seats=%d tickets=%d, want %d 0 %d 0",
				run, capacity, sold, free, tickets, params.GACapacity, params.SeatCount)
		}
	}
}

// checkConsecutiveIDs checks that ids are exactly 1..want, which RESTART IDENTITY guarantees.
func checkConsecutiveIDs(t *testing.T, kind string, ids []int64, want int) {
	t.Helper()
	if len(ids) != want {
		t.Fatalf("%d %s ids, want %d", len(ids), kind, want)
	}
	for i, id := range ids {
		if id != int64(i+1) {
			t.Fatalf("%s id at index %d = %d, want %d", kind, i, id, i+1)
		}
	}
}

func TestSeatLabel(t *testing.T) {
	tests := []struct {
		index int
		want  string
	}{
		{0, "A1"},
		{19, "A20"},
		{20, "B1"},
		{25*db.SeatsPerRow + 19, "Z20"},
		{26 * db.SeatsPerRow, "AA1"},
		{27 * db.SeatsPerRow, "AB1"},
	}
	for _, tt := range tests {
		if got := db.SeatLabel(tt.index); got != tt.want {
			t.Errorf("SeatLabel(%d) = %q, want %q", tt.index, got, tt.want)
		}
	}
}
