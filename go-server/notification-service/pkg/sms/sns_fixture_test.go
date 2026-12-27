package sms

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// snsFixturePath is the SNS fixture shared with the Java service.
const snsFixturePath = "../../../../docs/contract/providers/sns-publish.json"

type snsFixture struct {
	Clock           time.Time
	Region          string
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string
	Endpoint        string
	Cases           []struct {
		Name, SessionToken, To, Text string
		Request                      struct {
			Method, URL, Host, Path, Body string
			Headers                       map[string]string
		}
		CanonicalRequest, StringToSign, SignedHeaders, Signature string
	}
	SigV4Vector struct {
		Method, URL, Body, Service, Region, AccessKeyID, SecretAccessKey string
		Clock                                                            time.Time
		CanonicalRequest, StringToSign, Signature, Authorization         string
	} `json:"sigv4Vector"`
	NetworkError  struct{ ErrorPrefix string }
	InvalidNumber struct{ To, Error string }
	Settings      []struct {
		Name, Region, AccessKeyID, SecretAccessKey, SessionToken, Error string
	}
}

func loadSNSFixture(t *testing.T) snsFixture {
	t.Helper()
	raw, err := os.ReadFile(snsFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var f snsFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) == 0 || len(f.Settings) == 0 {
		t.Fatal("the fixture has no cases")
	}
	return f
}

// toServer sends a request to a test server while keeping the host it was
// signed for, so the signature is the one the real endpoint would get.
type toServer struct{ target *url.URL }

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.Clone(r.Context())
	out.Host = r.URL.Host
	out.URL.Scheme, out.URL.Host = s.target.Scheme, s.target.Host
	return http.DefaultTransport.RoundTrip(out)
}

// checkSteps proves the fixture's canonical request and string to sign are the
// ones behind the signature: the first is hashed into the second, and the
// second signed with the derived key gives the signature.
func checkSteps(t *testing.T, canonical, toSign, secret, signature string) {
	t.Helper()
	sum := sha256.Sum256([]byte(canonical))
	if !strings.HasSuffix(toSign, "\n"+hex.EncodeToString(sum[:])) {
		t.Fatal("stringToSign does not hash canonicalRequest")
	}
	lines := strings.Split(toSign, "\n")
	key := []byte("AWS4" + secret)
	for _, part := range strings.Split(lines[2], "/") {
		key = hmacSHA256(key, part)
	}
	if got := hex.EncodeToString(hmacSHA256(key, toSign)); got != signature {
		t.Fatalf("signature = %s, want %s", got, signature)
	}
}

// TestSNSRequestMatchesSharedFixture proves the exact request, which the Java gateway must reproduce.
func TestSNSRequestMatchesSharedFixture(t *testing.T) {
	f := loadSNSFixture(t)
	// A zone east of UTC, where the fixture's instant is already the next day.
	local := f.Clock.In(time.FixedZone("east", 5*3600+1800))
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var got *http.Request
			var body string
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got, body = r, string(b)
			}))
			defer srv.Close()
			g, err := NewSNS(f.Region, Credentials{
				AccessKeyID: f.AccessKeyID, SecretAccessKey: f.SecretAccessKey, SessionToken: c.SessionToken,
			}, "")
			if err != nil {
				t.Fatal(err)
			}
			if g.endpoint != c.Request.URL || g.endpoint != strings.Replace(f.Endpoint, "{region}", f.Region, 1) {
				t.Fatalf("endpoint = %s", g.endpoint)
			}
			target, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			g.client.Transport = toServer{target}
			g.now = func() time.Time { return local }
			if err := g.Send(context.Background(), c.To, c.Text); err != nil {
				t.Fatal(err)
			}
			if got.Method != c.Request.Method || got.Host != c.Request.Host || got.URL.RequestURI() != c.Request.Path {
				t.Fatalf("request = %s %s%s", got.Method, got.Host, got.URL.RequestURI())
			}
			if body != c.Request.Body {
				t.Fatalf("body = %q, want %q", body, c.Request.Body)
			}
			for name, want := range c.Request.Headers {
				if v := got.Header.Get(name); v != want {
					t.Errorf("%s = %q, want %q", name, v, want)
				}
			}
			if _, sent := got.Header["X-Amz-Security-Token"]; sent != (c.SessionToken != "") {
				t.Errorf("security token header sent = %v", sent)
			}
			if !strings.Contains(c.Request.Headers["Authorization"], "SignedHeaders="+c.SignedHeaders+", Signature="+c.Signature) {
				t.Error("fixture signedHeaders or signature disagree with Authorization")
			}
			checkSteps(t, c.CanonicalRequest, c.StringToSign, f.SecretAccessKey, c.Signature)
		})
	}
}

func TestSignV4MatchesSharedVector(t *testing.T) {
	v := loadSNSFixture(t).SigV4Vector
	req, err := http.NewRequestWithContext(context.Background(), v.Method, v.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	signV4(req, []byte(v.Body), v.Service, v.Region,
		Credentials{AccessKeyID: v.AccessKeyID, SecretAccessKey: v.SecretAccessKey}, v.Clock)
	if got := req.Header.Get("Authorization"); got != v.Authorization {
		t.Fatalf("Authorization =\n%s\nwant\n%s", got, v.Authorization)
	}
	checkSteps(t, v.CanonicalRequest, v.StringToSign, v.SecretAccessKey, v.Signature)
}

func TestSNSSettingsAndFailuresMatchSharedFixture(t *testing.T) {
	f := loadSNSFixture(t)
	for _, c := range f.Settings {
		t.Run(c.Name, func(t *testing.T) {
			_, err := NewSNS(c.Region, Credentials{
				AccessKeyID: c.AccessKeyID, SecretAccessKey: c.SecretAccessKey, SessionToken: c.SessionToken,
			}, "")
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != c.Error {
				t.Fatalf("error = %q, want %q", got, c.Error)
			}
		})
	}

	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	token := "test-token-DO-NOT-LOG"
	g, err := NewSNS(f.Region, Credentials{
		AccessKeyID: f.AccessKeyID, SecretAccessKey: f.SecretAccessKey, SessionToken: token,
	}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Send(context.Background(), f.InvalidNumber.To, "x"); err == nil || err.Error() != f.InvalidNumber.Error {
		t.Fatalf("invalid number: %v", err)
	}
	to := f.Cases[0].To
	err = g.Send(context.Background(), to, "x")
	if err == nil || !strings.HasPrefix(err.Error(), f.NetworkError.ErrorPrefix) {
		t.Fatalf("network error = %v", err)
	}
	for _, secret := range []string{f.SecretAccessKey, token, to} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaks a secret or a number: %v", err)
		}
	}
}
