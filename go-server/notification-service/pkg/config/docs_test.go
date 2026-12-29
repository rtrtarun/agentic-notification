package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// moduleRoot and docsRoot are relative to this package directory.
const (
	moduleRoot = "../.."
	docsRoot   = "../../../../docs"
)

// envRead finds the name of each environment variable the code reads: through
// os.Getenv or os.LookupEnv anywhere, or through this package's env helpers.
var envRead = regexp.MustCompile(`(?:Getenv|LookupEnv|env[A-Z][A-Za-z]*)\("([A-Z][A-Z0-9_]+)"`)

var (
	testFunc  = regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\(`)
	citedTest = regexp.MustCompile("`(Test[A-Za-z0-9_]+)`")
)

// TestDocumentsNameRealTests fails when the edge-case catalogue, the threat model, an ADR, a security page
// or the manual names a test that does not exist, or when an edge case names no test.
func TestDocumentsNameRealTests(t *testing.T) {
	have := map[string]bool{}
	err := filepath.WalkDir(moduleRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range testFunc.FindAllStringSubmatch(string(src), -1) {
			have[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan tests: %v", err)
	}
	pages := []string{"EDGE_CASES.md", "THREAT_MODEL.md"}
	for _, dir := range []string{"adr", "manual", "security"} {
		matches, err := filepath.Glob(filepath.Join(docsRoot, dir, "*.md"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("no pages in docs/%s: %v", dir, err)
		}
		for _, m := range matches {
			rel, _ := filepath.Rel(docsRoot, m)
			pages = append(pages, filepath.ToSlash(rel))
		}
	}
	for _, page := range pages {
		raw, err := os.ReadFile(filepath.Join(docsRoot, page))
		if err != nil {
			t.Fatalf("read %s: %v", page, err)
		}
		for _, m := range citedTest.FindAllStringSubmatch(string(raw), -1) {
			if !have[m[1]] {
				t.Errorf("docs/%s names %s, but no such test exists", page, m[1])
			}
		}
	}

	raw, err := os.ReadFile(filepath.Join(docsRoot, "EDGE_CASES.md"))
	if err != nil {
		t.Fatalf("read EDGE_CASES.md: %v", err)
	}
	rows := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| EC-") {
			continue
		}
		rows++
		if !citedTest.MatchString(line) {
			t.Errorf("edge case without a test: %s", strings.SplitN(line, "|", 3)[1])
		}
	}
	if rows < 50 {
		t.Errorf("found only %d edge cases; the table format probably changed", rows)
	}
}

// TestEveryEnvironmentVariableIsDocumented fails when the code reads a variable that
// the configuration reference or the manual does not name, so the docs cannot drift.
func TestEveryEnvironmentVariableIsDocumented(t *testing.T) {
	names := map[string]bool{}
	err := filepath.WalkDir(moduleRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range envRead.FindAllStringSubmatch(string(src), -1) {
			names[m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan sources: %v", err)
	}
	// The code reads these names through Secret, so the pattern does not find them.
	// AGENTPULSE_API_KEY belongs to cmd/mcp-server, not to the service.
	for _, n := range append(secretSettings(), "AGENTPULSE_API_KEY") {
		names[n] = true
		names[n+secretFileSuffix] = true
	}
	if len(names) < 50 {
		t.Fatalf("found only %d variables; the scan pattern is probably broken", len(names))
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, page := range []string{"configuration.md", "manual/environment.md"} {
		raw, err := os.ReadFile(filepath.Join(docsRoot, page))
		if err != nil {
			t.Fatalf("read %s: %v", page, err)
		}
		doc := string(raw)
		for _, n := range sorted {
			if !strings.Contains(doc, "`"+n+"`") {
				t.Errorf("docs/%s does not name %s", page, n)
			}
		}
	}
}
