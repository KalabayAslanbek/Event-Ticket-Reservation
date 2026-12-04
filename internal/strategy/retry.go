package strategy

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// RetryPolicy is the retry policy shared by the optimistic, Repeatable Read
// and Serializable strategies (thesis Section 3.5). After a conflict the
// strategy rolls back, waits and starts the whole transaction again;
// after MaxAttempts attempts it gives up.
type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration // upper bound of the wait after the first attempt
	MaxDelay    time.Duration // the upper bound doubles after every attempt up to MaxDelay
}

// DefaultRetry is used by all retrying strategies, so that differences
// in the results come from the strategies and not from the retry settings.
var DefaultRetry = RetryPolicy{
	MaxAttempts: 10,
	BaseDelay:   1 * time.Millisecond,
	MaxDelay:    100 * time.Millisecond,
}

// errConflict is returned by one attempt of a retrying strategy when it lost
// a conflict and the whole transaction has to be repeated.
var errConflict = errors.New("conflict")

// isSerializationFailure reports whether err is SQLSTATE 40001, with which
// Repeatable Read and Serializable abort the loser of a conflict. It may be
// raised by any statement, including COMMIT. Deadlocks (40P01) are not
// included: they are reported as errors (decision 5).
func isSerializationFailure(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40001"
}

// Wait blocks for the backoff after the given failed attempt (counted from 1),
// or until ctx is cancelled. The connection has already been returned to the
// pool at this point, so a waiting buyer does not hold one.
func (p RetryPolicy) Wait(ctx context.Context, attempt int) error {
	timer := time.NewTimer(p.delay(attempt, rand.Int64N))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// delay returns the wait after the given failed attempt with "full jitter":
// a uniformly random duration between 0 and BaseDelay * 2^(attempt-1), capped
// at MaxDelay. The random part spreads out buyers that collided at the same
// moment, so that they do not collide again. int64n(n) returns a random number
// in [0, n); tests pass a seeded source.
func (p RetryPolicy) delay(attempt int, int64n func(n int64) int64) time.Duration {
	bound := p.BaseDelay
	for i := 1; i < attempt && bound < p.MaxDelay; i++ {
		bound *= 2
	}
	bound = min(bound, p.MaxDelay)
	return time.Duration(int64n(int64(bound) + 1))
}
