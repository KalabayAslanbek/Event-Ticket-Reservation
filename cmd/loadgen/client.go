package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"
)

// requestTimeout is generous on purpose: under the pessimistic strategy
// a purchase may wait for a lock for a long time, and that waiting is what is
// measured, not an error.
const requestTimeout = 2 * time.Minute

// maxParallelDials limits how many TCP connections are being opened at the
// same moment. Docker Desktop on Windows refuses connections when about a
// thousand arrive at once.
const maxParallelDials = 64

// client talks to the ticket service.
type client struct {
	baseURL string
	http    *http.Client

	dialSlots chan struct{} // semaphore: one element per connection being opened
	dials     atomic.Int64  // connections opened so far
}

// newClient returns a client that keeps up to conns idle connections to the
// service. The default transport keeps only 2 per host, so most buyers would
// open a new TCP connection inside the measured time.
func newClient(baseURL string, conns int) *client {
	c := &client{baseURL: baseURL, dialSlots: make(chan struct{}, maxParallelDials)}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			select {
			case c.dialSlots <- struct{}{}: // blocks while maxParallelDials dials are running
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			defer func() { <-c.dialSlots }()
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, fmt.Errorf("after %d open connections: %w", c.dials.Load(), err)
			}
			c.dials.Add(1)
			return conn, nil
		},
		MaxIdleConns:        conns,
		MaxIdleConnsPerHost: conns,
		IdleConnTimeout:     2 * time.Minute,
	}
	c.http = &http.Client{Transport: transport, Timeout: requestTimeout}
	return c
}

// do sends a request with an optional JSON body and decodes a JSON answer
// into out. It always reads the body to the end, so that the connection goes
// back to the idle pool and can be reused.
func (c *client) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return 0, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, err
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("%s %s: status %d, invalid JSON %q: %w", method, path, resp.StatusCode, raw, err)
		}
	}
	return resp.StatusCode, nil
}

// waitReady polls the service until it answers, for at most timeout. In
// Compose, the load generator may start before the service listens.
func (c *client) waitReady(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		status, err := c.do(ctx, http.MethodGet, "/admin/verify", nil, nil)
		if err == nil && status == http.StatusOK {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("service at %s not ready after %v: status %d, %v", c.baseURL, timeout, status, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

type prepareRequest struct {
	Strategy   string `json:"strategy"`
	GACapacity int    `json:"gaCapacity"`
	SeatCount  int    `json:"seatCount"`
	UserCount  int    `json:"userCount"`
}

type prepareResponse struct {
	EventID int64   `json:"eventId"`
	SeatIDs []int64 `json:"seatIds"`
	UserIDs []int64 `json:"userIds"`
	Error   string  `json:"error"`
}

func (c *client) prepare(ctx context.Context, req prepareRequest) (prepareResponse, error) {
	var resp prepareResponse
	status, err := c.do(ctx, http.MethodPost, "/admin/prepare", req, &resp)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("prepare: status %d: %s", status, resp.Error)
	}
	return resp, err
}

type verifyResponse struct {
	OK         bool `json:"ok"`
	Violations []struct {
		Invariant string `json:"invariant"`
		Detail    string `json:"detail"`
	} `json:"violations"`
	Error string `json:"error"`
}

func (c *client) verify(ctx context.Context) (verifyResponse, error) {
	var resp verifyResponse
	status, err := c.do(ctx, http.MethodGet, "/admin/verify", nil, &resp)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("verify: status %d: %s", status, resp.Error)
	}
	return resp, err
}

// warmUp opens n connections to the service before the measurement, so that
// no buyer has to open one inside the measured time. A round sends n requests
// at the same moment; a request that finds an idle connection reuses it, the
// others open new ones, which then stay in the idle pool. Rounds are repeated
// until n connections are open, at most maxRounds times; it returns the
// number of open connections. If it falls short, the few buyers without a
// connection open one in the measured part, which the summary reports.
func (c *client) warmUp(ctx context.Context, n int, path string) (int, error) {
	const maxRounds = 20
	for round := 0; round < maxRounds && c.dials.Load() < int64(n); round++ {
		if err := c.warmUpRound(ctx, n, path); err != nil {
			return 0, err
		}
	}
	return int(c.dials.Load()), nil
}

func (c *client) warmUpRound(ctx context.Context, n int, path string) error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			status, err := c.do(ctx, http.MethodGet, path, nil, nil)
			if err == nil && status != http.StatusOK {
				err = fmt.Errorf("warm-up: GET %s: status %d", path, status)
			}
			errs[i] = err
		})
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// purchase is the record of one purchase request.
type purchase struct {
	Buyer    int
	UserID   int64
	TargetID int64 // event id for general admission, seat id for a seat
	Start    time.Time
	Latency  time.Duration // from sending the request to reading the whole answer
	Status   int
	Outcome  string
	Attempts int
	Reused   bool // the request used a connection that was already open
	Err      string
}

type purchaseResponse struct {
	Outcome  string `json:"outcome"`
	Attempts int    `json:"attempts"`
	Error    string `json:"error"`
}

// buy sends one purchase request to path and measures it.
func (c *client) buy(ctx context.Context, path string, userID int64) purchase {
	p := purchase{UserID: userID}
	// httptrace reports whether the request got an idle connection or had to open one.
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { p.Reused = info.Reused }}
	ctx = httptrace.WithClientTrace(ctx, trace)

	var resp purchaseResponse
	p.Start = time.Now()
	status, err := c.do(ctx, http.MethodPost, path, map[string]int64{"userId": userID}, &resp)
	p.Latency = time.Since(p.Start)
	p.Status, p.Outcome, p.Attempts = status, resp.Outcome, resp.Attempts
	switch {
	case err != nil:
		p.Err = err.Error()
	case resp.Error != "":
		p.Err = resp.Error
	}
	return p
}
