package jira

import (
	"net/netip"
	"testing"
)

func TestDestinations(t *testing.T) {
	for _, site := range []string{"http://demo.atlassian.net", "https://demo.atlassian.net.example.org", "https://demo.atlassian.net:443", "https://demo.atlassian.net/internal", "https://demo.atlassian.net/?x=y", "https://user@demo.atlassian.net"} {
		if _, err := (Config{AuthType: APIToken, Site: site, Email: "jira@example.test"}).BaseURL(); err == nil {
			t.Errorf("allowed unexpected Jira URL %s", site)
		}
	}
	for _, ip := range []string{"0.10.1.1", "169.254.169.254", "127.0.0.1", "192.168.1.1", "100.64.1.1", "::ffff:127.0.0.1", "fd00::33", "64:ff9b::7f00:1"} {
		if public(netip.MustParseAddr(ip)) {
			t.Errorf("accepted restricted address %s", ip)
		}
	}
	if !public(netip.MustParseAddr("8.8.8.8")) || !public(netip.MustParseAddr("2001:4860:4860::8888")) {
		t.Fatal("public address incorrectly rejected")
	}
}
