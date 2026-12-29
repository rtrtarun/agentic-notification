package event

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// tenantLiteral finds a fixed filter on the deployment's own workspace in SQL.
var tenantLiteral = regexp.MustCompile(`(tenant_id|\$[0-9]+) *(=|<>) *'default'`)

// allowedTenantLiterals are the files that still filter on 'default' in SQL, with the number of
// such filters. Each one is a job of the deployment (the pipeline, the work queue, retention,
// app tenants) or a console read that a hosted workspace cannot reach yet (milestone 50d). A
// hosted workspace reads through ForTenant views instead.
var allowedTenantLiterals = map[string]int{
	"pkg/attention/postgres.go":                3, // digests: not a workspace route yet
	"pkg/db/migrate.go":                        2, // column defaults
	"pkg/delivery/pgqueue.go":                  6, // dispatcher claims and the deliveries screen: not a workspace route
	"pkg/event/feed.go":                        1, // app tenants: <> 'default'
	"pkg/event/postgres_repository.go":         2, // the attention work queue of the deployment
	"pkg/event/recipient_lookup.go":            2, // app tenants: <> 'default'
	"pkg/feedback/postgres.go":                 1, // learning of the deployment
	"pkg/insights/tenant_feedback_postgres.go": 2, // app tenants: <> 'default'
	"pkg/learning/postgres.go":                 2, // learning of the deployment
	"pkg/learning/tuning_postgres.go":          7, // learning of the deployment and of app tenants
	"pkg/overrides/postgres.go":                2, // overrides of the deployment
}

// TestNoNewDefaultTenantFilters is the guard of milestone 50d against a missed literal: a new
// SQL filter on 'default' fails here. Before you add one, make sure that no hosted workspace
// can reach the query, and add the file here with a reason.
func TestNoNewDefaultTenantFilters(t *testing.T) {
	root := filepath.Join("..", "..")
	found := map[string]int{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if n := len(tenantLiteral.FindAll(body, -1)); n > 0 {
			rel, _ := filepath.Rel(root, path)
			found[filepath.ToSlash(rel)] = n
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for file, n := range found {
		if n > allowedTenantLiterals[file] {
			t.Errorf("%s has %d SQL filters on 'default', the limit is %d", file, n, allowedTenantLiterals[file])
		}
	}
	for file, n := range allowedTenantLiterals {
		if found[file] < n {
			t.Errorf("%s has %d SQL filters on 'default', fewer than %d: lower the limit", file, found[file], n)
		}
	}
	if len(found) == 0 {
		t.Fatal("found no file; the walk is probably broken")
	}
}
