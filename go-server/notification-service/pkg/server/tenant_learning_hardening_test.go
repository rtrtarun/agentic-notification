package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/appnotify"
	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/learning"
)

// auditEntries reads the audit trail through the console API.
func (e *notifyEnv) auditEntries(t *testing.T) []auth.AuditEntry {
	t.Helper()
	rr := call(e.s, http.MethodGet, "/api/audit", "", withKey)
	var out struct {
		Entries []auth.AuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("audit = %d %s %v", rr.Code, rr.Body.String(), err)
	}
	return out.Entries
}

func TestV1LearningDecisionAuditActorIsNotTheClaimedNameAlone(t *testing.T) {
	e := newNotifyEnv(t, nil)
	s := e.suggest(t, suggestion("task.assigned", -5), http.StatusCreated)
	// The app claims to be a console admin.
	body := `{"tenantId":"` + notifyTenant + `","decision":"approve","decidedBy":"` + adminEmail + `"}`
	if rr := e.do(http.MethodPost, suggestionsPath+"/"+s.ID+"/decision", body); rr.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rr.Code, rr.Body.String())
	}
	var found bool
	for _, a := range e.auditEntries(t) {
		if !strings.HasPrefix(a.Action, "tenant_learning.") {
			continue
		}
		if a.Actor != "app:"+apiKeyLabel {
			t.Errorf("%s actor = %q, want the app credential, never a claimed name", a.Action, a.Actor)
		}
		if a.Action == "tenant_learning.approve" {
			found = true
			if !strings.Contains(a.Detail, "decidedBy="+adminEmail) || !strings.Contains(a.Detail, "status=APPROVED") {
				t.Errorf("detail = %q, want the claimed decider and the status", a.Detail)
			}
		}
		if strings.Contains(a.Detail, "dismiss these quickly") {
			t.Errorf("audit holds the rationale: %q", a.Detail)
		}
	}
	if !found {
		t.Fatal("no approve entry in the audit trail")
	}
}

func TestV1LearningFailedDecisionsAreAudited(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)
	guarded := e.suggest(t, suggestion("task.created", -5), http.StatusCreated)
	e.mustOK(t, http.MethodPost, "/v1/rules", `{"tenantId":"`+notifyTenant+`","name":"created","attentionClass":"critical","matchAny":[{"eventTypes":["task.created"]}]}`, http.StatusCreated)
	decided := e.suggest(t, suggestion("task.assigned", -5), http.StatusCreated)
	e.decide(t, notifyTenant, decided.ID, "approve", http.StatusOK)

	e.decide(t, notifyTenant, guarded.ID, "approve", http.StatusForbidden)
	e.decide(t, notifyTenant, "ta-unknown", "approve", http.StatusNotFound)
	e.decide(t, notifyTenant, decided.ID, "approve", http.StatusConflict)

	want := map[string]string{
		guarded.ID:   "outcome=guardrail",
		"ta-unknown": "outcome=not_found",
		decided.ID:   "outcome=wrong_state",
	}
	got := map[string]string{}
	for _, a := range e.auditEntries(t) {
		if a.Action != "tenant_learning.approve.refused" {
			continue
		}
		if a.Actor != "app:"+apiKeyLabel {
			t.Errorf("refused actor = %q", a.Actor)
		}
		got[strings.TrimPrefix(a.Target, notifyTenant+"/")] = a.Detail
		if strings.Contains(a.Detail, "Asha") || strings.Contains(a.Detail, "dismiss") {
			t.Errorf("a refused entry holds a name or text: %q", a.Detail)
		}
	}
	for id, outcome := range want {
		if got[id] != outcome {
			t.Errorf("refused entry for %s = %q, want %q (all: %v)", id, got[id], outcome, got)
		}
	}
	// A validation failure decided nothing and is not audited.
	before := len(e.auditEntries(t))
	e.do(http.MethodPost, suggestionsPath+"/ta-x/decision", `{"tenantId":"`+notifyTenant+`","decision":"delete","decidedBy":"A"}`)
	if after := len(e.auditEntries(t)); after != before {
		t.Errorf("a 400 was audited: %d -> %d", before, after)
	}
}

func TestSuggestionsPerTenantAreCapped(t *testing.T) {
	e := newNotifyEnv(t, nil)
	for i := 0; i < learning.MaxOpenSuggestionsPerTenant; i++ {
		e.suggest(t, suggestion(fmt.Sprintf("task.kind%d", i), -5), http.StatusCreated)
	}
	rr := e.do(http.MethodPost, suggestionsPath, suggestion("task.one.too.many", -5))
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), fmt.Sprint(learning.MaxOpenSuggestionsPerTenant)) {
		t.Fatalf("over the cap = %d %s, want 409 naming the limit", rr.Code, rr.Body.String())
	}
	// An identical repeat is still accepted, and the count does not move.
	e.suggest(t, suggestion("task.kind0", -5), http.StatusCreated)
	if list := e.suggestions(t, "?tenantId="+notifyTenant); len(list) != learning.MaxOpenSuggestionsPerTenant {
		t.Fatalf("rows = %d, want %d", len(list), learning.MaxOpenSuggestionsPerTenant)
	}
}

// faultyAdjustments fails every read of one suggestion.
type faultyAdjustments struct {
	learning.TenantAdjustmentRepository
	err error
}

func (f faultyAdjustments) GetTenant(context.Context, string, string) (learning.Adjustment, error) {
	return learning.Adjustment{}, f.err
}

func (f faultyAdjustments) ListTenant(context.Context, string, string) ([]learning.Adjustment, error) {
	return nil, f.err
}

func TestV1Learning500PathLeaksNoTenantOrId(t *testing.T) {
	e := newNotifyEnv(t, nil)
	const secretID = "ta-secretsuggestionid"
	const secretText = "private rationale words"
	e.s.tenantLearning = learning.NewAppSuggestions(
		faultyAdjustments{learning.NewMemoryAdjustments(), errors.New("storage fault")},
		e.s.rules, e.s.tenantRules, noEvidence{}, nil,
		learning.AppSuggestionConfig{DefaultSource: appnotify.DefaultSource},
	).WithLogger(e.s.logger)

	decide := `{"tenantId":"` + notifyTenant + `","decision":"approve","decidedBy":"Zed Decider"}`
	submit := `{"tenantId":"` + notifyTenant + `","eventPattern":{"eventType":"task.assigned"},"delta":-5,"signalCount":3,"rationale":"` + secretText + `"}`
	for name, rr := range map[string]*httptest.ResponseRecorder{
		"decide": e.do(http.MethodPost, suggestionsPath+"/"+secretID+"/decision", decide),
		"submit": e.do(http.MethodPost, suggestionsPath, submit),
		"list":   e.do(http.MethodGet, suggestionsPath+"?tenantId="+notifyTenant, ""),
	} {
		if rr.Code != http.StatusInternalServerError {
			t.Errorf("%s = %d %s, want 500", name, rr.Code, rr.Body.String())
		}
		for _, secret := range []string{notifyTenant, secretID, "Zed Decider", secretText, "storage fault"} {
			if strings.Contains(rr.Body.String(), secret) {
				t.Errorf("%s response leaks %q: %s", name, secret, rr.Body.String())
			}
		}
	}
	logs := e.logs.String()
	if !strings.Contains(logs, "tenant learning request failed") {
		t.Fatalf("the fault was not logged: %s", logs)
	}
	for _, secret := range []string{notifyTenant, secretID, "Zed Decider", secretText} {
		if strings.Contains(logs, secret) {
			t.Errorf("logs leak %q", secret)
		}
	}
}
