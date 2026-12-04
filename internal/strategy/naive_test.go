package strategy_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/strategy"
)

// naive is the negative control of the test harness: read-then-write at
// Read Committed without a lock, a version check or a condition in the UPDATE.
// It is NOT one of the five strategies and exists only in test code, to show
// that the harness detects lost updates and seats sold twice.
type naive struct {
	pool *pgxpool.Pool
}

var _ strategy.Strategy = (*naive)(nil)

func (s *naive) BuyGA(ctx context.Context, eventID, userID int64) (strategy.Result, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return strategy.Result{}, fmt.Errorf("naive: begin: %w", err)
	}
	defer tx.Rollback(ctx)

	var capacity, sold int
	err = tx.QueryRow(ctx, `SELECT ga_capacity, ga_sold FROM events WHERE id = $1`, eventID).Scan(&capacity, &sold)
	if err != nil {
		return strategy.Result{}, fmt.Errorf("naive: read event: %w", err)
	}
	if sold >= capacity {
		return strategy.Result{Outcome: strategy.SoldOut, Attempts: 1}, nil
	}
	// Overwrites any increment committed since the read: a lost update.
	if _, err := tx.Exec(ctx, `UPDATE events SET ga_sold = $1 WHERE id = $2`, sold+1, eventID); err != nil {
		return strategy.Result{}, fmt.Errorf("naive: update event: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, NULL, now())
		RETURNING id`,
		eventID, userID).Scan(&ticketID)
	if err != nil {
		return strategy.Result{}, fmt.Errorf("naive: insert ticket: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return strategy.Result{}, fmt.Errorf("naive: commit: %w", err)
	}
	return strategy.Result{Outcome: strategy.Success, Attempts: 1, TicketID: ticketID}, nil
}

func (s *naive) BuySeat(ctx context.Context, seatID, userID int64) (strategy.Result, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return strategy.Result{}, fmt.Errorf("naive: begin: %w", err)
	}
	defer tx.Rollback(ctx)

	var eventID int64
	var status string
	err = tx.QueryRow(ctx, `SELECT event_id, status::text FROM seats WHERE id = $1`, seatID).Scan(&eventID, &status)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return strategy.Result{}, fmt.Errorf("naive: read seat: %w", err)
	}
	if status != "FREE" {
		return strategy.Result{Outcome: strategy.SoldOut, Attempts: 1}, nil
	}
	// Sells the seat again if another buyer sold it since the read.
	if _, err := tx.Exec(ctx, `UPDATE seats SET status = 'SOLD' WHERE id = $1`, seatID); err != nil {
		return strategy.Result{}, fmt.Errorf("naive: update seat: %w", err)
	}

	var ticketID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
		VALUES ($1, $2, $3, now())
		RETURNING id`,
		eventID, userID, seatID).Scan(&ticketID)
	if err != nil {
		return strategy.Result{}, fmt.Errorf("naive: insert ticket: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return strategy.Result{}, fmt.Errorf("naive: commit: %w", err)
	}
	return strategy.Result{Outcome: strategy.Success, Attempts: 1, TicketID: ticketID}, nil
}
