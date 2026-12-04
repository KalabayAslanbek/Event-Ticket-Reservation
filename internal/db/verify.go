package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Invariants checked after every run (thesis Section 3.7, NFR1).
const (
	InvariantGACapacity  = "ga_sold_exceeds_capacity" // ga_sold <= ga_capacity
	InvariantGACounter   = "ga_sold_mismatch"         // ga_sold = number of general-admission tickets
	InvariantSeatTickets = "seat_multiple_tickets"    // no seat has more than one ticket
	InvariantSeatStatus  = "seat_status_mismatch"     // a seat is SOLD exactly when it has a ticket
)

// Violation is one broken invariant found by Verify.
type Violation struct {
	Invariant string `json:"invariant"`
	Detail    string `json:"detail"`
}

// Verify checks the correctness invariants and returns the violations found,
// an empty slice when the data is consistent. All checks run in one read-only
// Repeatable Read transaction, so that they see one consistent snapshot.
func Verify(ctx context.Context, pool *pgxpool.Pool) ([]Violation, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("verify: begin: %w", err)
	}
	defer tx.Rollback(ctx)

	violations := []Violation{}

	rows, err := tx.Query(ctx, `
		SELECT e.id, e.ga_capacity, e.ga_sold,
		       (SELECT count(*) FROM tickets t WHERE t.event_id = e.id AND t.seat_id IS NULL)
		FROM events e
		ORDER BY e.id`)
	if err != nil {
		return nil, fmt.Errorf("verify: general admission: %w", err)
	}
	var eventID, gaTickets int64
	var capacity, sold int
	_, err = pgx.ForEachRow(rows, []any{&eventID, &capacity, &sold, &gaTickets}, func() error {
		if sold > capacity {
			violations = append(violations, Violation{InvariantGACapacity,
				fmt.Sprintf("event %d: ga_sold %d exceeds ga_capacity %d", eventID, sold, capacity)})
		}
		if int64(sold) != gaTickets {
			violations = append(violations, Violation{InvariantGACounter,
				fmt.Sprintf("event %d: ga_sold %d but %d general-admission tickets", eventID, sold, gaTickets)})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("verify: general admission: %w", err)
	}

	rows, err = tx.Query(ctx, `
		SELECT seat_id, count(*)
		FROM tickets
		WHERE seat_id IS NOT NULL
		GROUP BY seat_id
		HAVING count(*) > 1
		ORDER BY seat_id`)
	if err != nil {
		return nil, fmt.Errorf("verify: seat tickets: %w", err)
	}
	var seatID, tickets int64
	_, err = pgx.ForEachRow(rows, []any{&seatID, &tickets}, func() error {
		violations = append(violations, Violation{InvariantSeatTickets,
			fmt.Sprintf("seat %d has %d tickets", seatID, tickets)})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("verify: seat tickets: %w", err)
	}

	rows, err = tx.Query(ctx, `
		SELECT s.id, s.status::text, count(t.id)
		FROM seats s
		LEFT JOIN tickets t ON t.seat_id = s.id
		GROUP BY s.id
		HAVING (s.status = 'SOLD') <> (count(t.id) > 0)
		ORDER BY s.id`)
	if err != nil {
		return nil, fmt.Errorf("verify: seat status: %w", err)
	}
	var status string
	_, err = pgx.ForEachRow(rows, []any{&seatID, &status, &tickets}, func() error {
		violations = append(violations, Violation{InvariantSeatStatus,
			fmt.Sprintf("seat %d has status %s and %d tickets", seatID, status, tickets)})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("verify: seat status: %w", err)
	}

	return violations, nil
}
