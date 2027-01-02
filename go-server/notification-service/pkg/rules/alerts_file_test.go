package rules

import (
	"os"
	"path/filepath"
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
