package http

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
)

type eventResponse struct {
	EventID     int64  `json:"eventId"`
	Name        string `json:"name"`
	GACapacity  int    `json:"gaCapacity"`
	GARemaining int    `json:"gaRemaining"`
	SeatCount   int    `json:"seatCount"`
	FreeSeats   int    `json:"freeSeats"`
}

// getEvent reports the availability of an event (FR3): remaining
// general-admission tickets and free seats.
func (s *Server) getEvent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid event id")
		return
	}

	var resp eventResponse
	var gaSold int
	err = s.pool.QueryRow(r.Context(), `
		SELECT e.id, e.name, e.ga_capacity, e.ga_sold,
		       (SELECT count(*) FROM seats WHERE event_id = e.id),
		       (SELECT count(*) FROM seats WHERE event_id = e.id AND status = 'FREE')
		FROM events e
		WHERE e.id = $1`, id,
	).Scan(&resp.EventID, &resp.Name, &resp.GACapacity, &gaSold, &resp.SeatCount, &resp.FreeSeats)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "event not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	resp.GARemaining = resp.GACapacity - gaSold
	writeJSON(w, http.StatusOK, resp)
}
