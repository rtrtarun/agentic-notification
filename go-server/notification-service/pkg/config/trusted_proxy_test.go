package config

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

// trustedProxyFixture is the file that ClientAddressTest in Java also reads.
const trustedProxyFixture = "../../../../docs/contract/fixtures/client-address.json"

type proxySetting struct {
	Value string `json:"value"`
	Entry int    `json:"entry"`
}

func TestABadTrustedProxyStopsStartUp(t *testing.T) {
	raw, err := os.ReadFile(trustedProxyFixture)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		InvalidSettings  []proxySetting `json:"invalidSettings"`
		TrustAllSettings []proxySetting `json:"trustAllSettings"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for name, group := range map[string]struct {
		cases   []proxySetting
		message string
	}{
		"not an address": {fixture.InvalidSettings, "is not an IP address or a CIDR range"},
		"trusts all":     {fixture.TrustAllSettings, "trusts every address; give the range of your proxy"},
	} {
		if len(group.cases) == 0 {
			t.Fatalf("empty fixture: %s", name)
		}
		for _, c := range group.cases {
			t.Run(name+" "+c.Value, func(t *testing.T) {
				t.Setenv("TRUSTED_PROXY", c.Value)
				_, err := LoadConfig()
				want := fmt.Sprintf("invalid TRUSTED_PROXY: entry %d %s", c.Entry, group.message)
				if err == nil || err.Error() != want {
					t.Errorf("error = %v, want %q", err, want)
				}
			})
		}
	}
}

func TestTrustedProxyReadsAddressesAndRanges(t *testing.T) {
	t.Setenv("TRUSTED_PROXY", " 192.0.2.5 ,, 10.1.2.3/8, fd00::1 ")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(cfg.TrustedProxies), "[192.0.2.5/32 10.0.0.0/8 fd00::1/128]"; got != want {
		t.Errorf("TrustedProxies = %s, want %s", got, want)
	}
}
