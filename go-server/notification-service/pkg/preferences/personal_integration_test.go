//go:build integration

package preferences

import (
	"context"
	"reflect"
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresPersonalStoreContract runs the contract against a real database.
func TestPostgresPersonalStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "user_preferences")
	personalStoreContract(t, NewPostgresPersonalStore(conn))
}

// TestPostgresPersonalStoreBinaryParameters runs the contract with binary_parameters=yes.
func TestPostgresPersonalStoreBinaryParameters(t *testing.T) {
	personalStoreContract(t, NewPostgresPersonalStore(dbtest.OpenBinary(t)))
}

// TestPostgresStoreBinaryParameters saves and reads the workspace preferences with binary_parameters=yes.
func TestPostgresStoreBinaryParameters(t *testing.T) {
	store := NewPostgresStore(dbtest.OpenBinary(t))
	want := Default()
	want.MutedSources = []string{"github"}
	// The second save takes the ON CONFLICT path.
	for i := 0; i < 2; i++ {
		if err := store.Save(context.Background(), want); err != nil {
			t.Fatalf("save: %v", err)
		}
	}
	got, found, err := store.Load(context.Background())
	if err != nil || !found || !reflect.DeepEqual(got, want) {
		t.Fatalf("load = %+v %v %v, want %+v", got, found, err, want)
	}
}
