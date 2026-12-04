package strategy

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Pessimistic is pessimistic locking (thesis Listing 3.2). It locks the row
// with SELECT ... FOR UPDATE before checking it, at Read Committed. A
// concurrent buyer's SELECT ... FOR UPDATE waits for the lock until the first
// buyer commits and then returns the new version of the row, so the check
// always sees the latest committed value. The strategy never retries: a
// conflict means waiting, and every purchase takes exactly one attempt.
type Pessimistic struct {
	pool *pgxpool.Pool
}

var _ Strategy = (*Pessimistic)(nil)

func (s *Pessimistic) BuyGA(ctx context.Context, eventID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL READ COMMITTED
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Result{}, fmt.Errorf("pessimistic: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	defer tx.Rollback(ctx)

	var capacity, sold int
	err = tx.QueryRow(ctx, `
		SELECT ga_capacity, ga_sold FROM events WHERE id = $1 FOR UPDATE`,
		eventID).Scan(&capacity, &sold)
	if err != nil {
		return Result{}, fmt.Errorf("pessimistic: lock event: %w", err)
	}
	if sold >= capacity {
		return Result{Outcome: SoldOut, Attempts: 1}, nil
	}

	// The value computed from the read is safe to write: the row stays locked
	// until COMMIT, so nobody can change ga_sold in between.
	_, err = tx.Exec(ctx, `
		UPDATE events SET ga_sold = $1 WHERE id = $2`,
		sold+1, eventID)
	if err != nil {
		return Result{}, fmt.Errorf("pessimistic: update event: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, NULL, now())
		RETURNING id`,
		eventID, userID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("pessimistic: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("pessimistic: commit: %w", err)
	}
	return Result{Outcome: Success, Attempts: 1, TicketID: ticketID}, nil
}

func (s *Pessimistic) BuySeat(ctx context.Context, seatID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL READ COMMITTED
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Result{}, fmt.Errorf("pessimistic: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	defer tx.Rollback(ctx)

	var eventID int64
	var status string
	err = tx.QueryRow(ctx, `
		SELECT event_id, status FROM seats WHERE id = $1 FOR UPDATE`,
		seatID).Scan(&eventID, &status)
	if err != nil {
		return Result{}, fmt.Errorf("pessimistic: lock seat: %w", err)
	}
	if status != "FREE" {
		return Result{Outcome: SoldOut, Attempts: 1}, nil
	}

	_, err = tx.Exec(ctx, `
		UPDATE seats SET status = 'SOLD' WHERE id = $1`,
		seatID)
	if err != nil {
		return Result{}, fmt.Errorf("pessimistic: update seat: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, $3, now())
		RETURNING id`,
		eventID, userID, seatID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("pessimistic: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("pessimistic: commit: %w", err)
	}
	return Result{Outcome: Success, Attempts: 1, TicketID: ticketID}, nil
}
