package server

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

const forwardedForHeader = "X-Forwarded-For"

// maxPortDigits is the number of digits in the largest port number.
const maxPortDigits = 5

// clientAddress gives the address of the person or program that sent r. Usually, this is the address of the
// connection. If that address is in TRUSTED_PROXY, X-Forwarded-For can name a different address (milestone 45c,
// finding F11). Without a trusted proxy, all people behind a proxy have the address of the proxy.
func (s *Server) clientAddress(r *http.Request) string {
	address, _ := resolveClientAddress(peerHost(r), r.Header.Values(forwardedForHeader), s.cfg.TrustedProxies)
	return address
}

func peerHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// resolveClientAddress is the one rule for the client address. ClientAddress in Java has the same rule.
// docs/contract/fixtures/client-address.json tests the two. If the peer is not trusted, the answer is the peer.
// The header has no effect. If the peer is trusted, the function reads the entries of all header lines from right
// to left. It skips trusted entries. The first entry that is not trusted is the answer. An entry that is not an
// IP address stops the search, and the answer is the peer. If all entries are trusted, the answer is the leftmost
// entry. forwarded is true if the address came from the header.
func resolveClientAddress(peer string, lines []string, trusted []netip.Prefix) (address string, forwarded bool) {
	if len(lines) == 0 {
		return peer, false
	}
	peerAddr, err := netip.ParseAddr(peer)
	if err != nil || !trustedAddress(peerAddr.WithZone("").Unmap(), trusted) {
		return peer, false
	}
	entries := strings.Split(strings.Join(lines, ","), ",")
	var leftmost netip.Addr
	for i := len(entries) - 1; i >= 0; i-- {
		a, ok := forwardedAddress(entries[i])
		if !ok {
			return peer, false
		}
		if !trustedAddress(a, trusted) {
			return a.String(), true
		}
		leftmost = a
	}
	return leftmost.String(), true
}

func trustedAddress(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// forwardedAddress reads one header entry: "a.b.c.d", "a.b.c.d:port", "v6", "[v6]" or "[v6]:port".
func forwardedAddress(entry string) (netip.Addr, bool) {
	host := strings.Trim(entry, " \t")
	bracketed := strings.HasPrefix(host, "[")
	switch {
	case bracketed:
		inner, rest, closed := strings.Cut(host[1:], "]")
		if !closed || !strings.Contains(inner, ":") || (rest != "" && !validPortSuffix(rest)) {
			return netip.Addr{}, false
		}
		host = inner
	case strings.Count(host, ":") == 1:
		colon := strings.IndexByte(host, ':')
		if !validPortSuffix(host[colon:]) {
			return netip.Addr{}, false
		}
		host = host[:colon]
	}
	a, err := netip.ParseAddr(host)
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// validPortSuffix is true if s is a colon and then a port number.
func validPortSuffix(s string) bool {
	port, ok := strings.CutPrefix(s, ":")
	if !ok || len(port) > maxPortDigits {
		return false
	}
	_, err := strconv.ParseUint(port, 10, 16)
	return err == nil
}
