package strategy

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Atomic is the atomic conditional update (thesis Listing 3.5). The check and
// the modification are one UPDATE statement at Read Committed. A concurrent
// UPDATE of the same row waits for the row lock and then re-evaluates its
// WHERE condition on the new version of the row, so it cannot oversell.
// The strategy never retries: every purchase takes exactly one attempt.
type Atomic struct {
	pool *pgxpool.Pool
}

var _ Strategy = (*Atomic)(nil)

func (s *Atomic) BuyGA(ctx context.Context, eventID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL READ COMMITTED
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Result{}, fmt.Errorf("atomic: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, `
		UPDATE events SET ga_sold = ga_sold + 1
		WHERE id = $1 AND ga_sold < ga_capacity`,
		eventID)
	if err != nil {
		return Result{}, fmt.Errorf("atomic: update event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Result{Outcome: SoldOut, Attempts: 1}, nil
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, NULL, now())
		RETURNING id`,
		eventID, userID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("atomic: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("atomic: commit: %w", err)
	}
	return Result{Outcome: Success, Attempts: 1, TicketID: ticketID}, nil
}

func (s *Atomic) BuySeat(ctx context.Context, seatID, userID int64) (Result, error) {
	// BEGIN ISOLATION LEVEL READ COMMITTED
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Result{}, fmt.Errorf("atomic: begin: %w", err)
	}
	// ROLLBACK on every path that does not reach COMMIT; a no-op after COMMIT.
	defer tx.Rollback(ctx)

	var eventID int64
	err = tx.QueryRow(ctx, `
		UPDATE seats SET status = 'SOLD'
		WHERE id = $1 AND status = 'FREE'
		RETURNING event_id`,
		seatID).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{Outcome: SoldOut, Attempts: 1}, nil
	}
	if err != nil {
		return Result{}, fmt.Errorf("atomic: update seat: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, $3, now())
		RETURNING id`,
		eventID, userID, seatID).Scan(&ticketID)
	if err != nil {
		return Result{}, fmt.Errorf("atomic: insert ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Result{}, fmt.Errorf("atomic: commit: %w", err)
	}
	return Result{Outcome: Success, Attempts: 1, TicketID: ticketID}, nil
}
