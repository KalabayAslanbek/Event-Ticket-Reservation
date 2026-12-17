package strategy

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Serializable is the same code as RepeatableRead at the Serializable level
// (thesis Listing 3.4). PostgreSQL runs it with Serializable Snapshot
// Isolation: besides concurrent updates of the same row, it also aborts
// transactions whose reads and writes could not occur in any serial order.
// Both cases fail with SQLSTATE 40001, which may come from any statement
// including COMMIT; the attempt rolls back, waits and starts again.
type Serializable struct {
	pool  *pgxpool.Pool
	retry RetryPolicy
}

var _ Strategy = (*Serializable)(nil)

func (s *Serializable) BuyGA(ctx context.Context, eventID, userID int64) (Result, error) {
	for attempt := 1; ; attempt++ {
		res, err := s.buyGAOnce(ctx, eventID, userID)
		if !isSerializationFailure(err) {
			res.Attempts = attempt
			return res, err
		}
		if attempt == s.retry.MaxAttempts {
			return Result{Outcome: GaveUp, Attempts: attempt}, nil
		}
		if err := s.retry.Wait(ctx, attempt); err != nil {
			return Result{}, fmt.Errorf("serializable: backoff: %w", err)
		}
	}
}

// buyGAOnce is one attempt: a whole transaction from BEGIN to COMMIT or ROLLBACK.
func (s *Serializable) buyGAOnce(ctx context.Context, eventID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL SERIALIZABLE
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return Result{}, fmt.Errorf("serializable: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	// It also returns the connection to the pool before the backoff.
	defer tx.Rollback(ctx)

	var capacity, sold int
	err = tx.QueryRow(ctx, `
		SELECT ga_capacity, ga_sold FROM events WHERE id = $1`,
		eventID).Scan(&capacity, &sold)
	if err != nil {
		return Result{}, fmt.Errorf("serializable: read event: %w", err)
	}
	if sold >= capacity {
		return Result{Outcome: SoldOut}, nil
	}

	_, err = tx.Exec(ctx, `
		UPDATE events SET ga_sold = $1 WHERE id = $2`,
		sold+1, eventID)
	if err != nil {
		return Result{}, fmt.Errorf("serializable: update event: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, NULL, now())
		RETURNING id`,
		eventID, userID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("serializable: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("serializable: commit: %w", err)
	}
	return Result{Outcome: Success, TicketID: ticketID}, nil
}

func (s *Serializable) BuySeat(ctx context.Context, seatID, userID int64) (Result, error) {
	for attempt := 1; ; attempt++ {
		res, err := s.buySeatOnce(ctx, seatID, userID)
		if !isSerializationFailure(err) {
			res.Attempts = attempt
			return res, err
		}
		if attempt == s.retry.MaxAttempts {
			return Result{Outcome: GaveUp, Attempts: attempt}, nil
		}
		if err := s.retry.Wait(ctx, attempt); err != nil {
			return Result{}, fmt.Errorf("serializable: backoff: %w", err)
		}
	}
}

// buySeatOnce is one attempt: a whole transaction from BEGIN to COMMIT or ROLLBACK.
func (s *Serializable) buySeatOnce(ctx context.Context, seatID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL SERIALIZABLE
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return Result{}, fmt.Errorf("serializable: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	// It also returns the connection to the pool before the backoff.
	defer tx.Rollback(ctx)

	var eventID int64
	var status string
	err = tx.QueryRow(ctx, `
		SELECT event_id, status FROM seats WHERE id = $1`,
		seatID).Scan(&eventID, &status)
	if err != nil {
		return Result{}, fmt.Errorf("serializable: read seat: %w", err)
	}
	if status != "FREE" {
		return Result{Outcome: SoldOut}, nil
	}

	_, err = tx.Exec(ctx, `
		UPDATE seats SET status = 'SOLD' WHERE id = $1`,
		seatID)
	if err != nil {
		return Result{}, fmt.Errorf("serializable: update seat: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, $3, now())
		RETURNING id`,
		eventID, userID, seatID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("serializable: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("serializable: commit: %w", err)
	}
	return Result{Outcome: Success, TicketID: ticketID}, nil
}
