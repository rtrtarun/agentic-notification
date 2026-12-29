package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This test calls main with real pipes. It proves the wiring of the settings, stdin and stdout.
// It does not run in parallel, because it replaces os.Stdin and os.Stdout.
func TestMainAnswersToolCallsOnStdioWithTheConfiguredServiceAndKey(t *testing.T) {
	var key, path string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, path = r.Header.Get("X-API-Key"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[]}`))
	}))
	defer service.Close()
	t.Setenv("AGENTPULSE_URL", service.URL)
	t.Setenv("AGENTPULSE_API_KEY", "test-key")

	inRead, inWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, stdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inRead, outWrite
	defer func() { os.Stdin, os.Stdout = stdin, stdout }()

	// The request and the reply are small, so they stay in the pipe buffers.
	if _, err := inWrite.WriteString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_recent_events","arguments":{}}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	inWrite.Close()

	main()

	outWrite.Close()
	reply, err := io.ReadAll(outRead)
	if err != nil {
		t.Fatal(err)
	}
	if key != "test-key" || path != "/api/events" {
		t.Fatalf("the service got key %q and path %q", key, path)
	}
	if !strings.Contains(string(reply), `"id":1`) || strings.Contains(string(reply), `"isError":true`) {
		t.Fatalf("reply = %s", reply)
	}
}

func TestNewBackendReadsTheKeyFromAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("test-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTPULSE_URL", "http://localhost:8080")
	t.Setenv("AGENTPULSE_API_KEY", "")
	t.Setenv("AGENTPULSE_API_KEY_FILE", path)
	if _, err := newBackend(); err != nil {
		t.Fatalf("a key from a file: %v", err)
	}

	t.Setenv("AGENTPULSE_API_KEY", "test-key")
	_, err := newBackend()
	if err == nil || !strings.Contains(err.Error(), "not both") || strings.Contains(err.Error(), "test-key") {
		t.Fatalf("want a refusal of both forms without the value, got %v", err)
	}
}
