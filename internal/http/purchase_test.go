package http_test

import (
	"net/http"
	"testing"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/dbtest"
	api "github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/http"
)

// TestPurchaseSequential buys tickets one after another with the atomic
// strategy. Concurrent purchases are tested in package strategy.
func TestPurchaseSequential(t *testing.T) {
	h := api.NewServer(dbtest.Pool(t, 4)).Handler()
	status, body := do(t, h, "POST", "/admin/prepare",
		`{"strategy": "atomic", "gaCapacity": 2, "seatCount": 3, "userCount": 3}`)
	if status != http.StatusOK {
		t.Fatalf("prepare: status %d, body %v", status, body)
	}

	steps := []struct {
		name, path, body string
		wantStatus       int
		wantOutcome      string
	}{
		{"seat 1", "/seats/1/purchase", `{"userId": 1}`, http.StatusCreated, "SUCCESS"},
		{"seat 1 again", "/seats/1/purchase", `{"userId": 2}`, http.StatusConflict, "SOLD_OUT"},
		{"seat 2", "/seats/2/purchase", `{"userId": 2}`, http.StatusCreated, "SUCCESS"},
		{"GA 1", "/events/1/ga-tickets", `{"userId": 1}`, http.StatusCreated, "SUCCESS"},
		{"GA 2", "/events/1/ga-tickets", `{"userId": 2}`, http.StatusCreated, "SUCCESS"},
		{"GA over capacity", "/events/1/ga-tickets", `{"userId": 3}`, http.StatusConflict, "SOLD_OUT"},

		{"unknown seat", "/seats/4/purchase", `{"userId": 1}`, http.StatusNotFound, ""},
		{"unknown event", "/events/2/ga-tickets", `{"userId": 1}`, http.StatusNotFound, ""},
		{"unknown user", "/seats/3/purchase", `{"userId": 4}`, http.StatusNotFound, ""},
		{"missing user", "/seats/3/purchase", `{}`, http.StatusNotFound, ""},
		{"invalid seat id", "/seats/x/purchase", `{"userId": 1}`, http.StatusBadRequest, ""},
		{"malformed body", "/seats/3/purchase", `{"userId": `, http.StatusBadRequest, ""},
	}
	for _, st := range steps {
		status, body := do(t, h, "POST", st.path, st.body)
		if status != st.wantStatus {
			t.Fatalf("%s: status %d, body %v; want %d", st.name, status, body, st.wantStatus)
		}
		if st.wantOutcome == "" {
			continue
		}
		if body["outcome"] != st.wantOutcome || body["attempts"] != 1.0 {
			t.Errorf("%s: body %v; want outcome %s and 1 attempt", st.name, body, st.wantOutcome)
		}
		if _, hasTicket := body["ticketId"]; hasTicket != (st.wantOutcome == "SUCCESS") {
			t.Errorf("%s: body %v; ticketId must be present exactly on success", st.name, body)
		}
	}

	status, body = do(t, h, "GET", "/events/1", "")
	if status != http.StatusOK || body["gaRemaining"] != 0.0 || body["freeSeats"] != 1.0 {
		t.Errorf("availability: status %d, body %v; want 0 GA tickets and 1 free seat", status, body)
	}
	status, body = do(t, h, "GET", "/admin/verify", "")
	if status != http.StatusOK || body["ok"] != true {
		t.Errorf("verify: status %d, body %v", status, body)
	}
}

func TestPurchaseWithoutPrepare(t *testing.T) {
	h := api.NewServer(nil).Handler()
	if status, body := do(t, h, "POST", "/seats/1/purchase", `{"userId": 1}`); status != http.StatusNotFound {
		t.Errorf("status %d, body %v; want 404", status, body)
	}
}
