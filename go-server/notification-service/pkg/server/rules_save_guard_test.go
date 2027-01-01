package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/rules"
)

const suspectBody = `{"error":"the stored rules drop or weaken a locked rule that is in force; repair the stored rules"}`

// lyingRuleStore serves the stored rules until told to serve a list without the locked rule.
type lyingRuleStore struct {
	*rules.MemoryStore
	mu    sync.Mutex
	lying bool
}

func (l *lyingRuleStore) List(ctx context.Context) ([]policy.Rule, error) {
	l.mu.Lock()
	lying := l.lying
	l.mu.Unlock()
	list, err := l.MemoryStore.List(ctx)
	if err != nil || !lying {
		return list, err
	}
	out := list[:0]
	for _, r := range list {
		if !r.Locked {
			out = append(out, r)
		}
	}
	return out, nil
}

func (l *lyingRuleStore) lie() {
	l.mu.Lock()
	l.lying = true
	l.mu.Unlock()
}

// withSuspectableRules puts the server's engine behind a rules service whose store can drop the
// locked rule, as a direct write to policy_rules does. The gauge reads the new service.
func withSuspectableRules(t *testing.T, s *Server) (*lyingRuleStore, *rules.Service) {
	t.Helper()
	store := &lyingRuleStore{MemoryStore: rules.NewMemoryStore()}
	svc, err := rules.NewService(context.Background(), store, s.policyEngine, policy.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	s.rules = svc.WithLogger(quietLogger())
	s.initLearning()
	s.metrics.SetRulesRefused(svc.Refused)
	return store, svc
}

func TestARuleSaveOverASuspectStoreAnswers409(t *testing.T) {
	s := newAuthServer(t, nil)
	store, svc := withSuspectableRules(t, s)
	extra := call(s, http.MethodPost, "/api/rules", `{"name":"quiet-stars","when":{"source":"gitlab"},"then":{"attentionClass":"background"}}`, withKey)
	if extra.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", extra.Code, extra.Body.String())
	}
	list, _ := svc.List(context.Background())
	store.lie()

	var order []string
	for _, r := range list {
		if !r.Locked {
			order = append(order, `"`+r.ID+`"`)
		}
	}
	id := decode[policy.Rule](t, extra).ID
	for _, tt := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/rules", `{"name":"broad","when":{"source":"github"},"then":{"attentionClass":"background"}}`},
		{http.MethodPut, "/api/rules/" + id, `{"name":"quiet-stars","when":{"source":"github"},"then":{"attentionClass":"background"}}`},
		{http.MethodDelete, "/api/rules/" + id, ""},
		{http.MethodPost, "/api/rules/reorder", `{"ids":[` + strings.Join(order, ",") + `]}`},
	} {
		rr := call(s, tt.method, tt.path, tt.body, withKey)
		if rr.Code != http.StatusConflict || strings.TrimSpace(rr.Body.String()) != suspectBody {
			t.Fatalf("%s %s = %d %s, want 409", tt.method, tt.path, rr.Code, rr.Body.String())
		}
	}

	crit := webhook(s, "security_advisory", "sec-1", securityPayload)
	if crit.Code != http.StatusAccepted || !strings.Contains(crit.Body.String(), `"attentionClass":"critical"`) || !strings.Contains(crit.Body.String(), `"status":"sent"`) {
		t.Fatalf("a critical event after refused saves: %d %s", crit.Code, crit.Body.String())
	}
	if metrics := call(s, http.MethodGet, "/metrics", "", withKey).Body.String(); !strings.Contains(metrics, "\nrules_stored_list_refused 1\n") {
		t.Fatalf("the gauge must show the refused state:\n%s", metrics)
	}
}

func TestApplyingASuggestionOverASuspectStoreAnswers409AndStaysPending(t *testing.T) {
	s := newAuthServer(t, nil)
	store, _ := withSuspectableRules(t, s)
	dismissedPullRequests(t, s, 5)
	got := readSuggestions(t, s, withKey)
	if len(got.Suggestions) != 1 {
		t.Fatalf("suggestions = %+v", got)
	}
	store.lie()
	rr := call(s, http.MethodPost, "/api/learning/suggestions/"+got.Suggestions[0].ID+"/apply", "", withKey)
	if rr.Code != http.StatusConflict || strings.TrimSpace(rr.Body.String()) != suspectBody {
		t.Fatalf("apply = %d %s, want 409", rr.Code, rr.Body.String())
	}
	after := readSuggestions(t, s, withKey)
	if len(after.Suggestions) != 1 || after.Suggestions[0].Status != "pending" {
		t.Fatalf("the suggestion must stay pending: %+v", after)
	}
}
