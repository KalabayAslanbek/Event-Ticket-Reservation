package http

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/db"
	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/strategy"
)

// maxCount bounds the scenario parameters, to catch typos such as an extra zero.
const maxCount = 1_000_000

type prepareRequest struct {
	Strategy   string `json:"strategy"`
	GACapacity int    `json:"gaCapacity"`
	SeatCount  int    `json:"seatCount"`
	UserCount  int    `json:"userCount"`
}

func (p prepareRequest) validate() error {
	if !slices.Contains(strategy.Names, p.Strategy) {
		return fmt.Errorf("unknown strategy %q, expected one of %v", p.Strategy, strategy.Names)
	}
	if p.GACapacity < 0 || p.GACapacity > maxCount {
		return fmt.Errorf("gaCapacity must be between 0 and %d", maxCount)
	}
	if p.SeatCount < 0 || p.SeatCount > maxCount {
		return fmt.Errorf("seatCount must be between 0 and %d", maxCount)
	}
	if p.UserCount < 1 || p.UserCount > maxCount {
		return fmt.Errorf("userCount must be between 1 and %d", maxCount)
	}
	return nil
}

type prepareResponse struct {
	EventID int64   `json:"eventId"`
	SeatIDs []int64 `json:"seatIds"`
	UserIDs []int64 `json:"userIds"`
	// PoolSize is reported so that the load generator can record it with the results.
	PoolSize int32 `json:"poolSize"`
}

// prepare starts a new experiment run (FR4): it resets the data, creates the
// event, seats and users, and sets the strategy for all following purchases.
func (s *Server) prepare(w http.ResponseWriter, r *http.Request) {
	var req prepareRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := req.validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := strategy.New(req.Strategy, s.pool)
	if err != nil {
		writeInternalError(w, r, err)
		return
	}

	s.prepareMu.Lock()
	defer s.prepareMu.Unlock()
	start := time.Now()

	ctx := r.Context()
	if err := db.Reset(ctx, s.pool); err != nil {
		writeInternalError(w, r, err)
		return
	}
	seeded, err := db.Seed(ctx, s.pool, db.SeedParams{
		GACapacity: req.GACapacity,
		SeatCount:  req.SeatCount,
		UserCount:  req.UserCount,
	})
	if err != nil {
		writeInternalError(w, r, err)
		return
	}

	s.run.Store(&runState{
		strategy: st,
		eventID:  seeded.EventID,
		seatIDs:  idSet(seeded.SeatIDs),
		userIDs:  idSet(seeded.UserIDs),
	})
	slog.Info("prepared run",
		"strategy", req.Strategy,
		"gaCapacity", req.GACapacity,
		"seatCount", req.SeatCount,
		"userCount", req.UserCount,
		"duration", time.Since(start),
	)
	writeJSON(w, http.StatusOK, prepareResponse{
		EventID:  seeded.EventID,
		SeatIDs:  seeded.SeatIDs,
		UserIDs:  seeded.UserIDs,
		PoolSize: s.pool.Config().MaxConns,
	})
}

func idSet(ids []int64) map[int64]struct{} {
	set := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

type verifyResponse struct {
	OK         bool           `json:"ok"`
	Violations []db.Violation `json:"violations"`
}

// verify checks the correctness invariants after a run (FR5). Violations are
// the result of the check, not a failure of the request, so the answer is
// 200 either way; 500 means that the check itself could not run.
func (s *Server) verify(w http.ResponseWriter, r *http.Request) {
	violations, err := db.Verify(r.Context(), s.pool)
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, verifyResponse{OK: len(violations) == 0, Violations: violations})
}
