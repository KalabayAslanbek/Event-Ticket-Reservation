// Package strategy contains the concurrency-control strategies compared in the
// thesis (Section 3.5). Each strategy owns its whole database transaction, so
// that its SQL can be read in one place and compared with the other strategies.
package strategy

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Outcome is the result of a purchase as seen by the buyer.
type Outcome int

const (
	Success Outcome = iota // a ticket was issued
	SoldOut                // no ticket left, or the seat is taken
	GaveUp                 // maximum number of attempts reached
)

// String returns the name of the outcome used in HTTP responses.
func (o Outcome) String() string {
	switch o {
	case Success:
		return "SUCCESS"
	case SoldOut:
		return "SOLD_OUT"
	case GaveUp:
		return "GAVE_UP"
	}
	return fmt.Sprintf("Outcome(%d)", int(o))
}

// Result describes one purchase.
type Result struct {
	Outcome  Outcome
	Attempts int   // transactions started for this purchase
	TicketID int64 // set when Outcome == Success
}

// Strategy is implemented by every concurrency-control strategy (thesis Listing 3.1).
// A conflict between buyers is not an error: it ends in one of the outcomes.
// The error is returned only for unexpected failures, such as a lost connection.
type Strategy interface {
	BuyGA(ctx context.Context, eventID, userID int64) (Result, error)
	BuySeat(ctx context.Context, seatID, userID int64) (Result, error)
}

// Names lists the strategies that can be selected by /admin/prepare.
var Names = []string{"pessimistic", "optimistic", "repeatable-read", "serializable", "atomic"}

// New returns the strategy with the given name, using pool for all transactions.
func New(name string, pool *pgxpool.Pool) (Strategy, error) {
	switch name {
	case "pessimistic":
		return &Pessimistic{pool: pool}, nil
	case "optimistic":
		return &Optimistic{pool: pool, retry: DefaultRetry}, nil
	case "atomic":
		return &Atomic{pool: pool}, nil
	case "repeatable-read":
		return &RepeatableRead{pool: pool, retry: DefaultRetry}, nil
	case "serializable":
		return &Serializable{pool: pool, retry: DefaultRetry}, nil
	}
	return nil, fmt.Errorf("unknown strategy %q", name)
}
