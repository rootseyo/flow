package server

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	proxies, err := ParseTrustedProxies(" 172.16.0.0/12, 192.168.0.0/16 ,")
	if err != nil || len(proxies) != 2 {
		t.Fatalf("parse: %v %v", proxies, err)
	}
	if _, err := ParseTrustedProxies("172.16.0.0/40"); err == nil {
		t.Fatal("accepted an invalid network")
	}
	a := &api{ipHeader: "CF-Connecting-IP", proxies: proxies}
	plain := &api{ipHeader: "CF-Connecting-IP"}
	for _, c := range []struct {
		api          *api
		peer, header string
		want         string
	}{
		{a, "127.0.0.1:5000", "203.0.113.7", "203.0.113.7"},
		{a, "[::1]:5000", "2001:db8::1", "2001:db8::1"},
		// The Docker gateway is trusted only when configured.
		{a, "172.18.0.1:5000", "203.0.113.7", "203.0.113.7"},
		{plain, "172.18.0.1:5000", "203.0.113.7", "172.18.0.1"},
		{a, "[::ffff:172.18.0.1]:5000", "203.0.113.7", "203.0.113.7"},
		// Other peers cannot choose their address; malformed headers are ignored.
		{a, "198.51.100.9:5000", "203.0.113.7", "198.51.100.9"},
		{a, "172.18.0.1:5000", "203.0.113.7, 10.0.0.1", "172.18.0.1"},
		{a, "172.18.0.1:5000", "", "172.18.0.1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		if c.header != "" {
			r.Header.Set("CF-Connecting-IP", c.header)
		}
		if got := c.api.clientIP(r); got != c.want {
			t.Errorf("peer %s header %q: got %s want %s", c.peer, c.header, got, c.want)
		}
	}
}
