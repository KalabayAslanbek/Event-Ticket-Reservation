// Command server is the ticket service.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/db"
	api "github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/http"
)

const (
	defaultAddr        = "localhost:8080"
	defaultDatabaseURL = "postgres://tickets:tickets@localhost:5433/tickets"
	defaultPoolSize    = 20

	// shutdownTimeout is how long running requests may take to finish after Ctrl+C.
	shutdownTimeout = 10 * time.Second
)

func main() {
	if err := run(); err != nil {
		slog.Error("server failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	// ctx is cancelled on Ctrl+C or SIGTERM (docker stop).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr := envOr("ADDR", defaultAddr)
	databaseURL := envOr("DATABASE_URL", defaultDatabaseURL)
	poolSize, err := poolSizeFromEnv()
	if err != nil {
		return err
	}

	pool, err := db.NewPool(ctx, databaseURL, poolSize)
	if err != nil {
		return err
	}
	defer pool.Close()

	var version string
	if err := pool.QueryRow(ctx, `SHOW server_version`).Scan(&version); err != nil {
		return fmt.Errorf("query server version: %w", err)
	}
	slog.Info("connected to database",
		"server_version", version,
		"database", pool.Config().ConnConfig.Database,
		"pool_size", pool.Config().MaxConns,
	)

	srv := &http.Server{
		Addr:    addr,
		Handler: api.NewServer(pool).Handler(),
		// No read/write timeouts for whole requests: under the pessimistic strategy a purchase
		// may wait for a lock for a long time, and cutting it off would distort the results.
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	serveErr := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", addr)
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("listen: %w", err)
	case <-ctx.Done():
	}

	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("listen: %w", err)
	}
	return nil
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// poolSizeFromEnv reads POOL_SIZE, the fixed number of database connections.
func poolSizeFromEnv() (int32, error) {
	s := os.Getenv("POOL_SIZE")
	if s == "" {
		return defaultPoolSize, nil
	}
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("POOL_SIZE must be a positive integer, got %q", s)
	}
	return int32(n), nil
}
