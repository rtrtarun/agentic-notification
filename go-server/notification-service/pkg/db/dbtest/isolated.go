package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/agentpulse/notification-service/pkg/db"
)

// OpenIsolated creates a database of its own on the test server, migrates it and drops it
// when the test ends. Use it for a test that must know every row in a table, since the
// integration tests of different packages run at the same time on the shared database.
// It skips the test when no database is configured; the role needs CREATEDB.
func OpenIsolated(t testing.TB) *sql.DB {
	t.Helper()
	conn, _ := OpenIsolatedURL(t)
	return conn
}

// OpenIsolatedURL is OpenIsolated that also returns the address of the new database, for a test
// that starts a whole service against it.
func OpenIsolatedURL(t testing.TB) (*sql.DB, string) {
	t.Helper()
	admin := Open(t)
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("name the test database: %v", err)
	}
	name := "isolated_" + hex.EncodeToString(b[:])
	address, err := url.Parse(os.Getenv(EnvURL))
	if err != nil {
		t.Fatalf("%s must be a postgres:// URL: %v", EnvURL, err)
	}
	address.Path = "/" + name

	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	if _, err := admin.ExecContext(ctx, `CREATE DATABASE `+name); err != nil { //nolint:gosec // the name is generated here
		t.Fatalf("create test database: %v", err)
	}
	// Cleanups run last in, first out: the connection below closes before the drop, and
	// the drop runs before Open's cleanup closes admin.
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), `DROP DATABASE IF EXISTS `+name); err != nil { //nolint:gosec // the name is generated here
			t.Errorf("drop test database: %v", err)
		}
	})
	conn, err := db.Connect(ctx, address.String(), db.PoolConfig{MaxOpenConns: 4, MaxIdleConns: 2})
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.MigrateAll(ctx, conn); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	return conn, address.String()
}

// OpenBinary is OpenIsolated with binary_parameters=yes on the connection, as a deployment can
// set in DATABASE_URL. In that mode lib/pq sends a []byte argument as binary data, which a JSONB
// column refuses, so each store that writes JSONB runs its contract on this connection too.
func OpenBinary(t testing.TB) *sql.DB {
	t.Helper()
	_, address := OpenIsolatedURL(t)
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatalf("parse the test database address: %v", err)
	}
	query := parsed.Query()
	query.Set("binary_parameters", "yes")
	parsed.RawQuery = query.Encode()

	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	conn, err := db.Connect(ctx, parsed.String(), db.PoolConfig{MaxOpenConns: 4, MaxIdleConns: 2})
	if err != nil {
		t.Fatalf("connect with binary parameters: %v", err)
	}
	// Runs before the cleanup of OpenIsolatedURL, which drops the database.
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}
