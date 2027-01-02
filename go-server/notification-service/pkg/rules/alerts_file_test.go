package rules

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestTheLockedRulesAlertIsDefined checks deploy/prometheus/alerts.yml, because CI has no promtool,
// and checks that prometheus.yml loads the file.
func TestTheLockedRulesAlertIsDefined(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "..", "deploy", "prometheus")
	raw, err := os.ReadFile(filepath.Join(dir, "alerts.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Groups []struct {
			Rules []struct {
				Alert string `yaml:"alert"`
				Expr  string `yaml:"expr"`
				For   string `yaml:"for"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range file.Groups {
		for _, r := range g.Rules {
			if r.Alert == "LockedRulesRefused" {
				found = true
				if r.Expr != "max(rules_stored_list_refused) == 1" || r.For != "5m" {
					t.Fatalf("alert expression %q for %q", r.Expr, r.For)
				}
			}
		}
	}
	if !found {
		t.Fatal("alert LockedRulesRefused is missing")
	}
	cfgRaw, err := os.ReadFile(filepath.Join(dir, "prometheus.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		RuleFiles []string `yaml:"rule_files"`
	}
	if err := yaml.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.RuleFiles) != 1 || cfg.RuleFiles[0] != "/etc/prometheus/alerts.yml" {
		t.Fatalf("rule_files: %v", cfg.RuleFiles)
	}
}

// TestTheSLOAlertsAreDefined checks the phase 49e alerts: each alert exists, the burn-rate alerts
// use two windows, and the expressions use only metrics that docs/metrics.md lists.
func TestTheSLOAlertsAreDefined(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "..", "deploy", "prometheus")
	raw, err := os.ReadFile(filepath.Join(dir, "alerts.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Groups []struct {
			Rules []struct {
				Alert  string `yaml:"alert"`
				Record string `yaml:"record"`
				Expr   string `yaml:"expr"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	alerts := map[string]string{}
	records := map[string]bool{}
	var all strings.Builder
	for _, g := range file.Groups {
		for _, r := range g.Rules {
			all.WriteString(r.Expr + "\n")
			if r.Alert != "" {
				alerts[r.Alert] = r.Expr
			}
			if r.Record != "" {
				records[r.Record] = true
			}
		}
	}
	for _, name := range []string{"IngestAvailabilityFastBurn", "IngestAvailabilitySlowBurn", "QueueWaitFastBurn", "ReadLatencyP95High", "CriticalDeliveryFailed", "RateLimitedCritical"} {
		if _, ok := alerts[name]; !ok {
			t.Fatalf("alert %s is missing", name)
		}
	}
	for _, name := range []string{"IngestAvailabilityFastBurn", "IngestAvailabilitySlowBurn", "QueueWaitFastBurn"} {
		if strings.Count(alerts[name], " > ") != 2 || !strings.Contains(alerts[name], " and ") {
			t.Fatalf("alert %s needs two windows: %q", name, alerts[name])
		}
	}
	if !strings.Contains(alerts["CriticalDeliveryFailed"], `delivery_inline_total{result="failed"}`) {
		t.Fatalf("critical alert: %q", alerts["CriticalDeliveryFailed"])
	}
	if !strings.Contains(alerts["RateLimitedCritical"], `http_rate_limited_total{route="/api/events"}`) {
		t.Fatalf("rate limit alert: %q", alerts["RateLimitedCritical"])
	}
	// Every recorded series that an alert reads must exist.
	for _, name := range []string{"attention:ingest_errors:ratio_rate5m", "attention:ingest_errors:ratio_rate1h", "attention:ingest_errors:ratio_rate30m", "attention:ingest_errors:ratio_rate6h", "attention:queue_wait_slow:ratio_rate5m", "attention:queue_wait_slow:ratio_rate1h", "attention:read_latency_p95:seconds_rate5m"} {
		if !records[name] {
			t.Fatalf("recording rule %s is missing", name)
		}
	}
	docs, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "metrics.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`\b((?:http|delivery|attention|rules)_[a-z_]+)`).FindAllString(all.String(), -1) {
		base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(m, "_bucket"), "_count"), "_sum")
		if !strings.Contains(string(docs), "`"+base+"`") {
			t.Fatalf("metric %s is not in docs/metrics.md", m)
		}
	}
}
