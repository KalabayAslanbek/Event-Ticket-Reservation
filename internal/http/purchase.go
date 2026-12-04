package http

import (
	"net/http"
	"strconv"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/strategy"
)

type purchaseRequest struct {
	UserID int64 `json:"userId"`
}

type purchaseResponse struct {
	Outcome  string `json:"outcome"`
	Attempts int    `json:"attempts"`
	TicketID int64  `json:"ticketId,omitempty"`
}

// buyGA buys one general-admission ticket (FR1) with the active strategy.
func (s *Server) buyGA(w http.ResponseWriter, r *http.Request) {
	run, eventID, userID, ok := s.purchaseInput(w, r)
	if !ok {
		return
	}
	if eventID != run.eventID {
		writeError(w, http.StatusNotFound, "event not found")
		return
	}
	res, err := run.strategy.BuyGA(r.Context(), eventID, userID)
	s.writePurchase(w, r, res, err)
}

// buySeat buys one numbered seat (FR2) with the active strategy.
func (s *Server) buySeat(w http.ResponseWriter, r *http.Request) {
	run, seatID, userID, ok := s.purchaseInput(w, r)
	if !ok {
		return
	}
	if _, found := run.seatIDs[seatID]; !found {
		writeError(w, http.StatusNotFound, "seat not found")
		return
	}
	res, err := run.strategy.BuySeat(r.Context(), seatID, userID)
	s.writePurchase(w, r, res, err)
}

// purchaseInput parses the path id and the body of a purchase and checks the
// user against the ids of the current run. Unknown ids are rejected here,
// before any SQL runs, because the schema has no foreign keys and the atomic
// UPDATE cannot tell a sold seat from a missing one. On failure it writes the
// response and returns ok == false.
func (s *Server) purchaseInput(w http.ResponseWriter, r *http.Request) (run *runState, id, userID int64, ok bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id in path")
		return nil, 0, 0, false
	}
	var req purchaseRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, 0, 0, false
	}

	run = s.run.Load()
	if run == nil {
		writeError(w, http.StatusNotFound, "no run prepared; call /admin/prepare first")
		return nil, 0, 0, false
	}
	if _, found := run.userIDs[req.UserID]; !found {
		writeError(w, http.StatusNotFound, "user not found")
		return nil, 0, 0, false
	}
	return run, id, req.UserID, true
}

// purchaseStatus maps an outcome to the HTTP status of the response (thesis Section 3.6).
var purchaseStatus = map[strategy.Outcome]int{
	strategy.Success: http.StatusCreated,
	strategy.SoldOut: http.StatusConflict,
	// Giving up is temporary: the buyer may try again.
	strategy.GaveUp: http.StatusServiceUnavailable,
}

func (s *Server) writePurchase(w http.ResponseWriter, r *http.Request, res strategy.Result, err error) {
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	writeJSON(w, purchaseStatus[res.Outcome], purchaseResponse{
		Outcome:  res.Outcome.String(),
		Attempts: res.Attempts,
		TicketID: res.TicketID,
	})
}
