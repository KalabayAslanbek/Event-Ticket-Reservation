// Package http implements the HTTP interface of the ticket service
// (thesis Section 3.6): purchase, availability and administrative endpoints.
package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/strategy"
)

// Server holds the state shared by all handlers.
type Server struct {
	pool *pgxpool.Pool

	// prepareMu makes concurrent /admin/prepare requests run one after another.
	prepareMu sync.Mutex
	// run is replaced as a whole by every prepare and read without locking by
	// the other handlers. It is nil until the first prepare.
	run atomic.Pointer[runState]
}

// runState describes the data and the strategy of the current experiment run.
// It is never modified after it has been stored in Server.run.
type runState struct {
	strategy strategy.Strategy
	eventID  int64
	seatIDs  map[int64]struct{}
	userIDs  map[int64]struct{}
}

// NewServer returns a server that uses pool for all database access.
func NewServer(pool *pgxpool.Pool) *Server {
	return &Server{pool: pool}
}

// Handler returns the routes of the service.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /events/{id}/ga-tickets", s.buyGA)
	mux.HandleFunc("POST /seats/{id}/purchase", s.buySeat)
	mux.HandleFunc("GET /events/{id}", s.getEvent)
	mux.HandleFunc("POST /admin/prepare", s.prepare)
	mux.HandleFunc("GET /admin/verify", s.verify)
	return mux
}

// maxBodyBytes limits request bodies; all valid bodies are a few hundred bytes.
const maxBodyBytes = 1 << 20

// decodeJSON reads the request body into v. Unknown fields are rejected, so a
// misspelled scenario parameter is reported instead of silently ignored.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}
	if dec.More() {
		return errors.New("invalid request body: more than one JSON value")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("write response", "err", err)
	}
}

type errorResponse struct {
	Error string `json:"error"`
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorResponse{Error: msg})
}

// writeInternalError logs an unexpected failure and answers 500.
func writeInternalError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, err.Error())
}
