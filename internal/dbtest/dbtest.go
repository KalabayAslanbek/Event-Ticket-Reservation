// Package dbtest gives integration tests access to the test database.
package dbtest

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/KalabayAslanbek/Event-Ticket-Reservation/internal/db"
)

// lockKey identifies the advisory lock that serializes tests using the test database.
const lockKey = 1

// Pool connects to the database in TEST_DATABASE_URL with a pool of size
// connections and skips the test when the variable is not set.
//
// It refuses databases whose name does not end in _test, because the tests
// truncate all tables. go test runs the tests of different packages in
// parallel processes, so Pool also holds a PostgreSQL advisory lock until the
// test ends: tests that use the database run one at a time.
func Pool(t testing.TB, size int32) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()

	// The lock lives on its own connection, so it does not take a slot of the pool.
	lockConn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	var name string
	if err := lockConn.QueryRow(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(name, "_test") {
		lockConn.Close(ctx)
		t.Fatalf("refusing to run against database %q: name must end in _test", name)
	}
	if _, err := lockConn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		t.Fatal(err)
	}
	// Closing the session releases the lock.
	t.Cleanup(func() { lockConn.Close(context.Background()) })

	pool, err := db.NewPool(ctx, url, size)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}
