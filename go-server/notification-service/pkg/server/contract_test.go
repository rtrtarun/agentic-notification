package server

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/telemetry"
)

// The shared HTTP contract (docs/contract) is replayed against this service. The Java service replays
// the same files, so the two are held to one behaviour. See docs/contract/README.md for the format.

const (
	contractKey    = "contract-key"
	contractSecret = "contract-secret"
	contractDir    = "../../../../docs/contract"
	contractRules  = "../../config/rules.yaml"
)

type contractFile struct {
	Name string `json:"name"`
	// GoOnly marks a file only this service passes yet. This runner replays every file; the Java
	// runner skips the marked ones.
	GoOnly bool `json:"goOnly"`
	// Env is extra settings for this file's fresh service, applied on top of the shared environment.
	Env   map[string]string `json:"env"`
	Steps []contractStep    `json:"steps"`
}

type contractStep struct {
	Name    string `json:"name"`
	Request struct {
		Method  string            `json:"method"`
		Path    string            `json:"path"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
		RawBody *string           `json:"rawBody"`
		Sign    bool              `json:"sign"`
	} `json:"request"`
	Expect struct {
		Status       int                 `json:"status"`
		JSON         json.RawMessage     `json:"json"`
		Absent       []string            `json:"absent"`
		Present      []string            `json:"present"`
		AbsentInEach map[string][]string `json:"absentInEach"`
		// Headers are response headers that must have exactly these values; "*" means present
		// with any value.
		Headers map[string]string `json:"headers"`
		// TextContains must each be a whole line of the body; TextAbsent must appear nowhere in
		// it. They check answers that are not JSON.
		TextContains []string `json:"textContains"`
		TextAbsent   []string `json:"textAbsent"`
		// BodyEmpty requires an answer with no body at all (a JSON-RPC notification's 202).
		BodyEmpty bool `json:"bodyEmpty"`
		// Redirect checks the Location header: To is the address without its query, and each
		// Query entry is one parameter ("*" means present and not empty).
		Redirect *struct {
			To    string            `json:"to"`
			Query map[string]string `json:"query"`
		} `json:"redirect"`
		// TextJSON parses result.content[0].text (an MCP tool result) as JSON and subset-matches it.
		TextJSON json.RawMessage `json:"textJson"`
		// Traceparent checks the response's W3C traceparent header.
		Traceparent *struct {
			Present    bool   `json:"present"`
			TraceID    string `json:"traceId"`
			NotTraceID string `json:"notTraceId"`
			NotSpanID  string `json:"notSpanId"`
			Sampled    *bool  `json:"sampled"`
		} `json:"traceparent"`
	} `json:"expect"`
	Save map[string]string `json:"save"`
}

func TestContract(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(contractDir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no contract files in %s: %v", contractDir, err)
	}
	for _, path := range files {
		path := path
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var idp *http.Client
			if bytes.Contains(raw, []byte(fakeIssuer)) {
				provider := startFakeIssuer(t)
				idp = provider.Client()
				raw = bytes.ReplaceAll(raw, []byte(fakeIssuer), []byte(provider.URL))
			}
			var file contractFile
			if err := json.Unmarshal(raw, &file); err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			runContractFile(t, file, idp)
		})
	}
}

// fakeIssuer stands, in a file's settings and expectations, for the address of the fake identity
// provider that the runner starts.
const fakeIssuer = "{{fakeIssuer}}"

// startFakeIssuer serves a discovery document, signing keys and tokens. It is https, as the service
// requires. An authorization code "<subject>~<email>~<claim>" gives a signed ID token. <claim> sets
// email_verified: "true" and "false" are booleans, "string" is the text "true", "none" leaves it out.
// The token endpoint refuses each other code. See docs/contract/README.md.
func startFakeIssuer(t *testing.T) *httptest.Server {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize",
			"token_endpoint": srv.URL + "/token", "jwks_uri": srv.URL + "/keys",
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.PostFormValue("code"), "~")
		if len(parts) != 3 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		claims := map[string]any{"iss": srv.URL, "aud": "contract-client", "sub": parts[0], "email": parts[1],
			"nonce": "contract-nonce", "exp": time.Now().Add(time.Hour).Unix()}
		if v, ok := map[string]any{"true": true, "false": false, "string": "true"}[parts[2]]; ok {
			claims["email_verified"] = v
		}
		header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1"})
		body, _ := json.Marshal(claims)
		signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
		sum := sha256.Sum256([]byte(signing))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": signing + "." + base64.RawURLEncoding.EncodeToString(sig)})
	})
	srv = httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// envContractOnDatabase makes the runner use PostgreSQL (milestone 49a): each contract file gets a
// new database on the server of TEST_DATABASE_URL, so the role needs CREATEDB.
const envContractOnDatabase = "CONTRACT_ON_DATABASE"

// databaseClockMargin is the pause between steps on PostgreSQL. The database stamps a stored event
// with its own clock, and the service reads the digest window from the clock of its host.
const databaseClockMargin = 100 * time.Millisecond

// contractDatabaseURL is "" (the memory stores), unless envContractOnDatabase is set.
func contractDatabaseURL(t *testing.T) string {
	t.Helper()
	if os.Getenv(envContractOnDatabase) == "" {
		return ""
	}
	_, address := dbtest.OpenIsolatedURL(t)
	return address
}

func newContractServer(t *testing.T, env map[string]string, idp *http.Client) http.Handler {
	t.Helper()
	t.Setenv("API_KEY", contractKey)
	t.Setenv("GITHUB_WEBHOOK_SECRET", contractSecret)
	t.Setenv("RULES_PATH", contractRules)
	t.Setenv("ATTENTION_CLASSIFY", "false")
	t.Setenv("ATTENTION_BUDGET_PER_HOUR", "0")
	t.Setenv("LEARNING_MIN_PEOPLE", "1") // the contract has one caller, the API key; the distinct-people rule is tested in each service
	t.Setenv("DATABASE_URL", contractDatabaseURL(t))
	t.Setenv("REDIS_URL", "")
	t.Setenv("AUTH_BOOTSTRAP_EMAIL", "admin@contract.test")
	t.Setenv("AUTH_BOOTSTRAP_PASSWORD", "a long contract admin password")
	t.Setenv("AUTH_SIGNUP", "approval")
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewServer(context.Background(), cfg, quietLogger())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = s.closeAll() })
	if s.oidc != nil && idp != nil {
		s.oidc.WithHTTPClient(idp) // trusts the fake provider's certificate
	}
	return s.Handler()
}

func runContractFile(t *testing.T, file contractFile, idp *http.Client) {
	handler := newContractServer(t, file.Env, idp)
	vars := map[string]string{}
	lastStep := time.Now().UTC()
	for _, step := range file.Steps {
		// A wall clock can tick as slowly as a millisecond (Windows). Wait for a new tick so that anything a step
		// stores is later than anything an earlier step stored, as "held since the last digest" needs.
		for !time.Now().UTC().After(lastStep) {
		}
		if os.Getenv(envContractOnDatabase) != "" {
			time.Sleep(databaseClockMargin)
		}
		path := step.Request.Path
		for k, v := range vars {
			path = strings.ReplaceAll(path, "{{"+k+"}}", v)
		}
		path = requestTarget(t, path)
		var body []byte
		switch {
		case step.Request.RawBody != nil:
			body = []byte(*step.Request.RawBody)
		case len(step.Request.Body) > 0:
			body = step.Request.Body
		}
		for k, v := range vars {
			body = bytes.ReplaceAll(body, []byte("{{"+k+"}}"), []byte(v))
		}
		req := httptest.NewRequest(step.Request.Method, path, bytes.NewReader(body))
		for k, v := range step.Request.Headers {
			req.Header.Set(k, v)
		}
		if step.Request.Sign {
			mac := hmac.New(sha256.New, []byte(contractSecret))
			mac.Write(body)
			req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		lastStep = time.Now().UTC()

		answer, _ := io.ReadAll(rr.Body)
		if rr.Code != step.Expect.Status {
			t.Fatalf("%s: status %d, want %d (body %s)", step.Name, rr.Code, step.Expect.Status, answer)
		}
		if tp := step.Expect.Traceparent; tp != nil {
			header := rr.Header().Get("traceparent")
			if !tp.Present {
				if header != "" {
					t.Fatalf("%s: want no traceparent, got %q", step.Name, header)
				}
			} else {
				sc, ok := telemetry.ParseTraceparent(header)
				switch {
				case !ok:
					t.Fatalf("%s: want a valid traceparent, got %q", step.Name, header)
				case tp.TraceID != "" && hex.EncodeToString(sc.TraceID[:]) != tp.TraceID:
					t.Fatalf("%s: trace id %q, want %s", step.Name, header, tp.TraceID)
				case tp.NotTraceID != "" && hex.EncodeToString(sc.TraceID[:]) == tp.NotTraceID:
					t.Fatalf("%s: the trace must not be %s: %q", step.Name, tp.NotTraceID, header)
				case tp.NotSpanID != "" && hex.EncodeToString(sc.SpanID[:]) == tp.NotSpanID:
					t.Fatalf("%s: the span must be new, got %q", step.Name, header)
				case tp.Sampled != nil && sc.Sampled != *tp.Sampled:
					t.Fatalf("%s: sampled %v, want %v (%q)", step.Name, sc.Sampled, *tp.Sampled, header)
				}
			}
		}
		if step.Expect.BodyEmpty && len(answer) != 0 {
			t.Fatalf("%s: want no body, got %s", step.Name, answer)
		}
		for name, want := range step.Expect.Headers {
			if got := rr.Header().Get(name); got != want && (want != "*" || got == "") {
				t.Fatalf("%s: header %s = %q, want %q", step.Name, name, got, want)
			}
		}
		if want := step.Expect.Redirect; want != nil {
			location, err := url.Parse(rr.Header().Get("Location"))
			if err != nil {
				t.Fatalf("%s: bad Location: %v", step.Name, err)
			}
			query := location.Query()
			location.RawQuery = ""
			if location.String() != want.To {
				t.Fatalf("%s: redirect to %q, want %q", step.Name, location, want.To)
			}
			for name, value := range want.Query {
				if got := query.Get(name); got != value && (value != "*" || got == "") {
					t.Fatalf("%s: query %s = %q, want %q", step.Name, name, got, value)
				}
			}
		}
		for _, want := range step.Expect.TextContains {
			if !strings.Contains("\n"+string(answer), "\n"+want+"\n") {
				t.Fatalf("%s: no line %q in:\n%s", step.Name, want, answer)
			}
		}
		for _, never := range step.Expect.TextAbsent {
			if strings.Contains(string(answer), never) {
				t.Fatalf("%s: %q must not appear in:\n%s", step.Name, never, answer)
			}
		}
		var got map[string]any
		if len(step.Expect.JSON) > 0 || len(step.Expect.Absent) > 0 || len(step.Expect.Present) > 0 || len(step.Expect.AbsentInEach) > 0 || len(step.Save) > 0 || len(step.Expect.TextJSON) > 0 {
			if err := json.Unmarshal(answer, &got); err != nil {
				t.Fatalf("%s: answer is not a JSON object: %s", step.Name, answer)
			}
		}
		if len(step.Expect.JSON) > 0 {
			var want any
			if err := json.Unmarshal(step.Expect.JSON, &want); err != nil {
				t.Fatal(err)
			}
			if msg := subsetOf(want, got, "$"); msg != "" {
				t.Fatalf("%s: %s (body %s)", step.Name, msg, answer)
			}
		}
		if len(step.Expect.TextJSON) > 0 {
			text, _ := lookup(got, "result.content.0.text").(string)
			var inner, want any
			if err := json.Unmarshal([]byte(text), &inner); err != nil {
				t.Fatalf("%s: the tool result text is not JSON: %q", step.Name, text)
			}
			if err := json.Unmarshal(step.Expect.TextJSON, &want); err != nil {
				t.Fatal(err)
			}
			if msg := subsetOf(want, inner, "$text"); msg != "" {
				t.Fatalf("%s: %s (text %s)", step.Name, msg, text)
			}
		}
		for _, k := range step.Expect.Absent {
			if _, ok := got[k]; ok {
				t.Fatalf("%s: %q must be absent (body %s)", step.Name, k, answer)
			}
		}
		for _, k := range step.Expect.Present {
			if _, ok := got[k]; !ok {
				t.Fatalf("%s: %q must be present (body %s)", step.Name, k, answer)
			}
		}
		for arr, keys := range step.Expect.AbsentInEach {
			items, _ := got[arr].([]any)
			for _, item := range items {
				obj, _ := item.(map[string]any)
				for _, k := range keys {
					if _, ok := obj[k]; ok {
						t.Fatalf("%s: %s element must not have %q", step.Name, arr, k)
					}
				}
			}
		}
		for name, key := range step.Save {
			vars[name] = fmt.Sprint(lookup(got, key))
		}
	}
}

// subsetOf reports how got differs from want, or "" when every written key matches. Arrays must have
// the same length and match element by element.
func subsetOf(want, got any, at string) string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: want an object, got %v", at, got)
		}
		for k, wv := range w {
			gv, present := g[k]
			if !present {
				return fmt.Sprintf("%s.%s: missing", at, k)
			}
			if msg := subsetOf(wv, gv, at+"."+k); msg != "" {
				return msg
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return fmt.Sprintf("%s: want %d elements, got %v", at, len(w), got)
		}
		for i := range w {
			if msg := subsetOf(w[i], g[i], fmt.Sprintf("%s[%d]", at, i)); msg != "" {
				return msg
			}
		}
	default:
		if want != got {
			return fmt.Sprintf("%s: want %v, got %v", at, want, got)
		}
	}
	return ""
}

// lookup follows a dotted path through the answer; a number selects an array element ("rules.0.id").
func lookup(v any, path string) any {
	for _, part := range strings.Split(path, ".") {
		switch node := v.(type) {
		case map[string]any:
			v = node[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(node) {
				return nil
			}
			v = node[i]
		default:
			return nil
		}
	}
	return v
}

// requestTarget returns the path and query a request is sent to. A step may name an absolute URL
// saved from an earlier answer (an action link); the in-process handler has no host, so only the
// path and query are used.
func requestTarget(t *testing.T, path string) string {
	t.Helper()
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		return path
	}
	u, err := url.Parse(path)
	if err != nil {
		t.Fatalf("bad absolute url in a contract step: %v", err)
	}
	return u.RequestURI()
}
