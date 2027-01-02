package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
)

// Event classes of the load. Each one maps to a GitHub event type that the default rules classify.
const (
	classCritical   = "critical"
	classStandard   = "standard"
	classBackground = "background"
)

var eventTypeOf = map[string]string{
	classCritical:   "security_advisory",
	classStandard:   "push",
	classBackground: "star",
}

// mix holds the shares of the three classes and of the two ingest paths. Shares are fractions.
type mix struct {
	critical, standard float64 // background is the rest
	apiShare           float64 // fraction sent to /api/events; the rest are signed webhooks
}

// pickClass chooses a class from a draw in [0,1).
func (m mix) pickClass(draw float64) string {
	switch {
	case draw < m.critical:
		return classCritical
	case draw < m.critical+m.standard:
		return classStandard
	}
	return classBackground
}

func (m mix) validate() error {
	if m.critical < 0 || m.standard < 0 || m.critical+m.standard > 1 {
		return fmt.Errorf("critical and standard shares must be at least 0 and add up to at most 1")
	}
	if m.apiShare < 0 || m.apiShare > 1 {
		return fmt.Errorf("api share must be between 0 and 1")
	}
	return nil
}

// sign returns the GitHub signature header value of a body.
func sign(secret string, body []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(body)
	return "sha256=" + hex.EncodeToString(h.Sum(nil))
}

// buildRequest makes the request for one arrival. The runID keeps ids unique across runs.
func buildRequest(base, runID string, seq int, class string, viaAPI bool, apiKey, secret string) (*http.Request, error) {
	id := fmt.Sprintf("lg-%s-%d", runID, seq)
	repo := "loadgen/bench"
	if viaAPI {
		body, _ := json.Marshal(map[string]any{"id": id, "source": "github", "eventType": eventTypeOf[class],
			"repository": repo, "payload": map[string]any{"seq": seq}})
		req, err := http.NewRequest(http.MethodPost, base+"/api/events", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", apiKey)
		return req, nil
	}
	body, _ := json.Marshal(map[string]any{"repository": map[string]any{"full_name": repo}, "seq": seq})
	req, err := http.NewRequest(http.MethodPost, base+"/webhooks/github", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", eventTypeOf[class])
	req.Header.Set("X-GitHub-Delivery", id)
	req.Header.Set("X-Hub-Signature-256", sign(secret, body))
	return req, nil
}

// newDraw returns a draw function over a seeded source, so a run can be repeated.
func newDraw(seed int64) func() float64 {
	r := rand.New(rand.NewSource(seed))
	return r.Float64
}
