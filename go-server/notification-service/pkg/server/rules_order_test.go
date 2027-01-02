package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
)

func TestCriticalEventStaysCriticalAfterARefusedRulesReorder(t *testing.T) {
	// A custom rules file with a broad locked standard rule below the locked critical rule.
	file := filepath.Join(t.TempDir(), "rules.yaml")
	const yaml = `rules:
  - name: github-security-advisory
    locked: true
    when: {source: github, eventType: security_advisory}
    then: {attentionClass: critical, reason: security vulnerability detected}
  - name: github-broad
    locked: true
    when: {source: github}
    then: {attentionClass: standard, reason: broad}
`
	if err := os.WriteFile(file, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newDeliveryServer(t, func(c *config.Config) { c.RulesPath = file })
	var list struct {
		Rules []struct {
			ID     string `json:"id"`
			Locked bool   `json:"locked"`
		} `json:"rules"`
	}
	rr := call(s, http.MethodGet, "/api/rules", "", withKey)
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var locked []string
	ids := make([]string, 0, len(list.Rules))
	for _, r := range list.Rules {
		ids = append(ids, r.ID)
		if r.Locked {
			locked = append(locked, r.ID)
		}
	}
	if len(locked) < 2 {
		t.Fatalf("need two locked rules, got %d", len(locked))
	}
	ids[0], ids[1] = ids[1], ids[0]
	body, _ := json.Marshal(map[string][]string{"ids": ids})
	if rr := call(s, http.MethodPost, "/api/rules/reorder", string(body), withKey); rr.Code != http.StatusBadRequest {
		t.Fatalf("a swap of locked rules: %d %s, want 400", rr.Code, rr.Body.String())
	}
	crit := webhook(s, "security_advisory", "sec-order-1", securityPayload)
	if crit.Code >= 300 || !strings.Contains(crit.Body.String(), `"attentionClass":"critical"`) || !strings.Contains(crit.Body.String(), `"status":"sent"`) {
		t.Fatalf("a critical event must stay critical and be sent inline: %d %s", crit.Code, crit.Body.String())
	}
}
