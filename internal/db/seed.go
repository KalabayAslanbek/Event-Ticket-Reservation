package db

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SeatsPerRow is the number of seats in one row of seat labels (A1..A20, B1..).
const SeatsPerRow = 20

// SeedParams are the scenario parameters that determine the data of a run.
type SeedParams struct {
	GACapacity int
	SeatCount  int
	UserCount  int
}

// Seeded holds the identifiers of the rows created by Seed.
type Seeded struct {
	EventID int64
	SeatIDs []int64
	UserIDs []int64
}

// Reset deletes all data and restarts the identity sequences, so that the ids
// of every run start at 1. TRUNCATE also leaves no dead rows behind, so a run
// is not slowed down by the updates of the previous one.
func Reset(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, `TRUNCATE tickets, seats, users, events RESTART IDENTITY`); err != nil {
		return fmt.Errorf("reset: %w", err)
	}
	return nil
}

// Seed creates one event with its general-admission capacity, its seats and
// the users of a run in one transaction, then refreshes the planner statistics.
func Seed(ctx context.Context, pool *pgxpool.Pool, p SeedParams) (Seeded, error) {
	var s Seeded

	tx, err := pool.Begin(ctx)
	if err != nil {
		return s, fmt.Errorf("seed: begin: %w", err)
	}
	// Rollback after a successful Commit is a no-op, so this only undoes failed seeds.
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx,
		`INSERT INTO events (name, ga_capacity) VALUES ('Demo event', $1) RETURNING id`,
		p.GACapacity,
	).Scan(&s.EventID)
	if err != nil {
		return s, fmt.Errorf("seed: insert event: %w", err)
	}

	labels := make([]string, p.SeatCount)
	for i := range labels {
		labels[i] = SeatLabel(i)
	}
	rows, err := tx.Query(ctx,
		`INSERT INTO seats (event_id, label)
		 SELECT $1, label FROM unnest($2::text[]) WITH ORDINALITY AS l(label, n)
		 ORDER BY n
		 RETURNING id`,
		s.EventID, labels,
	)
	if err != nil {
		return s, fmt.Errorf("seed: insert seats: %w", err)
	}
	if s.SeatIDs, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
		return s, fmt.Errorf("seed: insert seats: %w", err)
	}

	rows, err = tx.Query(ctx,
		`INSERT INTO users (name)
		 SELECT 'user-' || n FROM generate_series(1, $1::integer) AS n
		 RETURNING id`,
		p.UserCount,
	)
	if err != nil {
		return s, fmt.Errorf("seed: insert users: %w", err)
	}
	if s.UserIDs, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
		return s, fmt.Errorf("seed: insert users: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return s, fmt.Errorf("seed: commit: %w", err)
	}

	if _, err := pool.Exec(ctx, `ANALYZE events, seats, users, tickets`); err != nil {
		return s, fmt.Errorf("seed: analyze: %w", err)
	}
	return s, nil
}

// SeatLabel returns the label of the i-th seat (0-based): rows of SeatsPerRow
// seats named A, B, ..., Z, AA, AB, ... and numbered from 1.
func SeatLabel(i int) string {
	return rowName(i/SeatsPerRow) + strconv.Itoa(i%SeatsPerRow+1)
}

// rowName converts a 0-based row index to letters: 0 -> A, 25 -> Z, 26 -> AA.
func rowName(row int) string {
	name := ""
	for row >= 0 {
		name = string(rune('A'+row%26)) + name
		row = row/26 - 1
	}
	return name
}
