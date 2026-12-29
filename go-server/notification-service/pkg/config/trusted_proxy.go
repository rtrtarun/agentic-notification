package config

import (
	"fmt"
	"net/netip"
	"strings"
)

// ParseTrustedProxies reads TRUSTED_PROXY. The value is a list with commas. Each entry is an IP address or a
// CIDR range, IPv4 or IPv6. One address becomes a range that holds only that address. The function ignores empty
// entries. An empty list trusts no proxy. It refuses a range of length 0, such as 0.0.0.0/0 or ::/0, because
// such a range trusts every address. An error gives the position of the bad entry (the first is 1). It does
// not give the text of the entry. The function refuses a zone and an IPv4-mapped IPv6 address. Write an IPv4
// proxy in IPv4 form.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for i, entry := range strings.Split(raw, ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		prefix, ok := parseProxyEntry(entry)
		if !ok {
			return nil, fmt.Errorf("invalid TRUSTED_PROXY: entry %d is not an IP address or a CIDR range", i+1)
		}
		if prefix.Bits() == 0 {
			return nil, fmt.Errorf("invalid TRUSTED_PROXY: entry %d trusts every address; give the range of your proxy", i+1)
		}
		out = append(out, prefix)
	}
	return out, nil
}

func parseProxyEntry(entry string) (netip.Prefix, bool) {
	if strings.Contains(entry, "/") {
		p, err := netip.ParsePrefix(entry)
		if err != nil || p.Addr().Is4In6() {
			return netip.Prefix{}, false
		}
		return p.Masked(), true
	}
	a, err := netip.ParseAddr(entry)
	if err != nil || a.Zone() != "" || a.Is4In6() {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, a.BitLen()), true
}
