package main

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// checkTarget refuses a target that is not local or private, unless allowRemote is set.
// This stops a benchmark from loading a deployed system by mistake.
func checkTarget(raw string, allowRemote bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("target %q is not an http or https URL", raw)
	}
	if allowRemote {
		return nil
	}
	host := u.Hostname()
	if host == "localhost" || !strings.Contains(host, ".") && net.ParseIP(host) == nil {
		// A name without a dot is a local or container name, for example go-1.
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
		return nil
	}
	return fmt.Errorf("target %q is not local or private; use -allow-remote only with the owner's approval", raw)
}
