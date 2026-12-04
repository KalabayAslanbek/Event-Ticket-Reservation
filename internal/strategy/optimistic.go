package strategy

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Optimistic is optimistic locking (thesis Listing 3.3). It reads the row
// without a lock at Read Committed and makes the UPDATE conditional on the
// version it read. If a concurrent buyer committed first, the version has
// changed and the UPDATE changes no row: the attempt rolls back, waits
// according to the retry policy and starts again from the first read.
type Optimistic struct {
	pool  *pgxpool.Pool
	retry RetryPolicy
}

var _ Strategy = (*Optimistic)(nil)

func (s *Optimistic) BuyGA(ctx context.Context, eventID, userID int64) (Result, error) {
	for attempt := 1; ; attempt++ {
		res, err := s.buyGAOnce(ctx, eventID, userID)
		if !errors.Is(err, errConflict) {
			res.Attempts = attempt
			return res, err
		}
		if attempt == s.retry.MaxAttempts {
			return Result{Outcome: GaveUp, Attempts: attempt}, nil
		}
		if err := s.retry.Wait(ctx, attempt); err != nil {
			return Result{}, fmt.Errorf("optimistic: backoff: %w", err)
		}
	}
}

// buyGAOnce is one attempt: a whole transaction from BEGIN to COMMIT or ROLLBACK.
func (s *Optimistic) buyGAOnce(ctx context.Context, eventID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL READ COMMITTED
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Result{}, fmt.Errorf("optimistic: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	// It also returns the connection to the pool before the backoff.
	defer tx.Rollback(ctx)

	var capacity, sold int
	var version int64
	err = tx.QueryRow(ctx, `
		SELECT ga_capacity, ga_sold, version FROM events WHERE id = $1`,
		eventID).Scan(&capacity, &sold, &version)
	if err != nil {
		return Result{}, fmt.Errorf("optimistic: read event: %w", err)
	}
	if sold >= capacity {
		return Result{Outcome: SoldOut}, nil
	}

	tag, err := tx.Exec(ctx, `
		UPDATE events SET ga_sold = $1, version = version + 1
		WHERE id = $2 AND version = $3`,
		sold+1, eventID, version)
	if err != nil {
		return Result{}, fmt.Errorf("optimistic: update event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Result{}, errConflict
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, NULL, now())
		RETURNING id`,
		eventID, userID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("optimistic: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("optimistic: commit: %w", err)
	}
	return Result{Outcome: Success, TicketID: ticketID}, nil
}

func (s *Optimistic) BuySeat(ctx context.Context, seatID, userID int64) (Result, error) {
	for attempt := 1; ; attempt++ {
		res, err := s.buySeatOnce(ctx, seatID, userID)
		if !errors.Is(err, errConflict) {
			res.Attempts = attempt
			return res, err
		}
		if attempt == s.retry.MaxAttempts {
			return Result{Outcome: GaveUp, Attempts: attempt}, nil
		}
		if err := s.retry.Wait(ctx, attempt); err != nil {
			return Result{}, fmt.Errorf("optimistic: backoff: %w", err)
		}
	}
}

// buySeatOnce is one attempt: a whole transaction from BEGIN to COMMIT or ROLLBACK.
func (s *Optimistic) buySeatOnce(ctx context.Context, seatID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL READ COMMITTED
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Result{}, fmt.Errorf("optimistic: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	// It also returns the connection to the pool before the backoff.
	defer tx.Rollback(ctx)

	var eventID, version int64
	var status string
	err = tx.QueryRow(ctx, `
		SELECT event_id, status, version FROM seats WHERE id = $1`,
		seatID).Scan(&eventID, &status, &version)
	if err != nil {
		return Result{}, fmt.Errorf("optimistic: read seat: %w", err)
	}
	if status != "FREE" {
		return Result{Outcome: SoldOut}, nil
	}

	tag, err := tx.Exec(ctx, `
		UPDATE seats SET status = 'SOLD', version = version + 1
		WHERE id = $1 AND version = $2`,
		seatID, version)
	if err != nil {
		return Result{}, fmt.Errorf("optimistic: update seat: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Result{}, errConflict
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, $3, now())
		RETURNING id`,
		eventID, userID, seatID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("optimistic: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("optimistic: commit: %w", err)
	}
	return Result{Outcome: Success, TicketID: ticketID}, nil
}
