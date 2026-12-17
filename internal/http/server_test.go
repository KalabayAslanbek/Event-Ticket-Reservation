package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/db"
	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/dbtest"
	api "github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/http"
)

// do sends a request to h and returns the status code and the decoded JSON body.
// Responses produced by the router itself (unknown path, wrong method) are plain
// text; their body is not decoded.
func do(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	var decoded map[string]any
	if rec.Header().Get("Content-Type") == "application/json" {
		if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("%s %s: invalid JSON %q: %v", method, path, rec.Body.String(), err)
		}
	}
	return rec.Code, decoded
}

const prepareBody = `{"strategy": "atomic", "gaCapacity": 100, "seatCount": 50, "userCount": 30}`

func TestPrepareAndGetEvent(t *testing.T) {
	h := api.NewServer(dbtest.Pool(t, 4)).Handler()

	status, body := do(t, h, "POST", "/admin/prepare", prepareBody)
	if status != http.StatusOK {
		t.Fatalf("prepare: status %d, body %v", status, body)
	}
	if body["eventId"] != 1.0 || len(body["seatIds"].([]any)) != 50 || len(body["userIds"].([]any)) != 30 ||
		body["poolSize"] != 4.0 {
		t.Errorf("prepare: unexpected body %v", body)
	}

	status, body = do(t, h, "GET", "/events/1", "")
	if status != http.StatusOK {
		t.Fatalf("get event: status %d, body %v", status, body)
	}
	want := map[string]float64{"gaCapacity": 100, "gaRemaining": 100, "seatCount": 50, "freeSeats": 50}
	for field, value := range want {
		if body[field] != value {
			t.Errorf("get event: %s = %v, want %v", field, body[field], value)
		}
	}

	tests := []struct {
		method, path string
		wantStatus   int
	}{
		{"GET", "/events/2", http.StatusNotFound},
		{"GET", "/events/abc", http.StatusBadRequest},
		{"POST", "/events/1", http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		if status, _ := do(t, h, tt.method, tt.path, ""); status != tt.wantStatus {
			t.Errorf("%s %s: status %d, want %d", tt.method, tt.path, status, tt.wantStatus)
		}
	}
}

// Validation happens before any database access, so this test needs no database.
func TestPrepareRejectsInvalidRequests(t *testing.T) {
	h := api.NewServer(nil).Handler()
	tests := map[string]string{
		"unknown strategy": `{"strategy": "read-committed", "gaCapacity": 1, "seatCount": 1, "userCount": 1}`,
		"unknown field":    `{"strategy": "atomic", "capacity": 1, "seatCount": 1, "userCount": 1}`,
		"negative count":   `{"strategy": "atomic", "gaCapacity": -1, "seatCount": 1, "userCount": 1}`,
		"no users":         `{"strategy": "atomic", "gaCapacity": 1, "seatCount": 1, "userCount": 0}`,
		"malformed JSON":   `{"strategy": "atomic",`,
		"two JSON values":  `{"strategy": "atomic", "userCount": 1} {}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			status, resp := do(t, h, "POST", "/admin/prepare", body)
			if status != http.StatusBadRequest || resp["error"] == nil {
				t.Errorf("status %d, body %v; want 400 with an error message", status, resp)
			}
		})
	}
}

// TestVerify breaks the data in one way per case and checks that /admin/verify
// reports exactly the violated invariants.
func TestVerify(t *testing.T) {
	pool := dbtest.Pool(t, 4)
	h := api.NewServer(pool).Handler()

	tests := []struct {
		name string
		sql  string
		want []string
	}{
		{"fresh data", ``, nil},
		{"consistent manual purchases", `
			UPDATE events SET ga_sold = 1;
			UPDATE seats SET status = 'SOLD' WHERE id = 3;
			INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
			VALUES (1, 1, NULL, now()), (1, 2, 3, now());`, nil},
		{"oversold general admission", `UPDATE events SET ga_sold = ga_capacity + 1`,
			[]string{db.InvariantGACapacity, db.InvariantGACounter}},
		{"counter without tickets", `UPDATE events SET ga_sold = 1`,
			[]string{db.InvariantGACounter}},
		{"ticket without counter", `
			INSERT INTO tickets (event_id, user_id, seat_id, purchased_at) VALUES (1, 1, NULL, now())`,
			[]string{db.InvariantGACounter}},
		{"seat sold twice", `
			UPDATE seats SET status = 'SOLD' WHERE id = 1;
			INSERT INTO tickets (event_id, user_id, seat_id, purchased_at)
			VALUES (1, 1, 1, now()), (1, 2, 1, now());`,
			[]string{db.InvariantSeatTickets}},
		{"sold seat without ticket", `UPDATE seats SET status = 'SOLD' WHERE id = 1`,
			[]string{db.InvariantSeatStatus}},
		{"ticket for free seat", `
			INSERT INTO tickets (event_id, user_id, seat_id, purchased_at) VALUES (1, 1, 2, now())`,
			[]string{db.InvariantSeatStatus}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, body := do(t, h, "POST", "/admin/prepare", prepareBody); status != http.StatusOK {
				t.Fatalf("prepare: status %d, body %v", status, body)
			}
			if tt.sql != "" {
				if _, err := pool.Exec(context.Background(), tt.sql); err != nil {
					t.Fatal(err)
				}
			}

			status, body := do(t, h, "GET", "/admin/verify", "")
			if status != http.StatusOK {
				t.Fatalf("verify: status %d, body %v", status, body)
			}
			var got []string
			for _, v := range body["violations"].([]any) {
				got = append(got, v.(map[string]any)["invariant"].(string))
			}
			slices.Sort(got)
			got = slices.Compact(got)
			want := slices.Sorted(slices.Values(tt.want))
			if !slices.Equal(got, want) || body["ok"] != (len(want) == 0) {
				t.Errorf("verify: ok=%v violations %v, want %v", body["ok"], body["violations"], want)
			}
		})
	}
}
