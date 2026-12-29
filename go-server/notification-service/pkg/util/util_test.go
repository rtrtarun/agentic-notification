package util

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteJSONSendsTheStatusTheContentTypeAndTheBody(t *testing.T) {
	rec := httptest.NewRecorder()

	WriteJSON(rec, http.StatusTeapot, ErrorResponse{Error: "no coffee"})

	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content type = %q", got)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"no coffee"}` {
		t.Fatalf("body = %q", got)
	}
}

func TestWriteJSONKeepsTheStatusWhenThePayloadCannotBeEncoded(t *testing.T) {
	rec := httptest.NewRecorder()

	WriteJSON(rec, http.StatusOK, make(chan int))

	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}
}
