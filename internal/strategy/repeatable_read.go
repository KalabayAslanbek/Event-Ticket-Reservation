package strategy

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RepeatableRead leaves correctness to the database (thesis Listing 3.4). It
// reads, checks and writes without a lock or a version at Repeatable Read
// (snapshot isolation). If a concurrent buyer changed the row after the
// snapshot was taken, the UPDATE fails with SQLSTATE 40001; the attempt rolls
// back, waits according to the retry policy and starts again.
type RepeatableRead struct {
	pool  *pgxpool.Pool
	retry RetryPolicy
}

var _ Strategy = (*RepeatableRead)(nil)

func (s *RepeatableRead) BuyGA(ctx context.Context, eventID, userID int64) (Result, error) {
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
			return Result{}, fmt.Errorf("repeatable-read: backoff: %w", err)
		}
	}
}

// buyGAOnce is one attempt: a whole transaction from BEGIN to COMMIT or ROLLBACK.
func (s *RepeatableRead) buyGAOnce(ctx context.Context, eventID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL REPEATABLE READ
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return Result{}, fmt.Errorf("repeatable-read: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	// It also returns the connection to the pool before the backoff.
	defer tx.Rollback(ctx)

	var capacity, sold int
	err = tx.QueryRow(ctx, `
		SELECT ga_capacity, ga_sold FROM events WHERE id = $1`,
		eventID).Scan(&capacity, &sold)
	if err != nil {
		return Result{}, fmt.Errorf("repeatable-read: read event: %w", err)
	}
	if sold >= capacity {
		return Result{Outcome: SoldOut}, nil
	}

	_, err = tx.Exec(ctx, `
		UPDATE events SET ga_sold = $1 WHERE id = $2`,
		sold+1, eventID)
	if err != nil {
		return Result{}, fmt.Errorf("repeatable-read: update event: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, NULL, now())
		RETURNING id`,
		eventID, userID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("repeatable-read: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("repeatable-read: commit: %w", err)
	}
	return Result{Outcome: Success, TicketID: ticketID}, nil
}

func (s *RepeatableRead) BuySeat(ctx context.Context, seatID, userID int64) (Result, error) {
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
			return Result{}, fmt.Errorf("repeatable-read: backoff: %w", err)
		}
	}
}

// buySeatOnce is one attempt: a whole transaction from BEGIN to COMMIT or ROLLBACK.
func (s *RepeatableRead) buySeatOnce(ctx context.Context, seatID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL REPEATABLE READ
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return Result{}, fmt.Errorf("repeatable-read: begin: %w", err)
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
		return Result{}, fmt.Errorf("repeatable-read: read seat: %w", err)
	}
	if status != "FREE" {
		return Result{Outcome: SoldOut}, nil
	}

	_, err = tx.Exec(ctx, `
		UPDATE seats SET status = 'SOLD' WHERE id = $1`,
		seatID)
	if err != nil {
		return Result{}, fmt.Errorf("repeatable-read: update seat: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, $3, now())
		RETURNING id`,
		eventID, userID, seatID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("repeatable-read: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("repeatable-read: commit: %w", err)
	}
	return Result{Outcome: Success, TicketID: ticketID}, nil
}
