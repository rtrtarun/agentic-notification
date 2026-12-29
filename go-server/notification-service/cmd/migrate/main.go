// Command migrate creates or updates the database schema and exits. The Go service does the same at start-up;
// this command exists so other services that share the database (the Java service, tests) can have the schema
// without running the whole service. Every statement is idempotent, so running it twice is safe.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db"
)

// timeout is long because the first build of an index on a large table can take many minutes.
const timeout = 2 * time.Hour

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "migrate failed:", err)
		os.Exit(1)
	}
	fmt.Println("schema is up to date")
}

func run() error {
	url, err := config.Secret("DATABASE_URL")
	if err != nil {
		return err
	}
	if url == "" {
		return fmt.Errorf("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	conn, err := db.Connect(ctx, url, db.PoolConfig{})
	if err != nil {
		return err
	}
	defer conn.Close()
	return db.MigrateAll(ctx, conn)
}
