package jira

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// NetworkOptions adapts outbound connections to enterprise networks. TLS
// certificate verification is always on; there is no option to disable it.
type NetworkOptions struct {
	// Proxy selects an HTTP(S) proxy per request (nil for direct connections).
	Proxy func(*http.Request) (*url.URL, error)
	// ProxyAddress is the host:port the dialer may reach even when it is a
	// private address. All other destinations must be public addresses on port 443.
	ProxyAddress string
	// RootCAs extends trust, for example with a TLS-inspecting proxy's CA.
	RootCAs *x509.CertPool
}

// NetworkFromEnvironment reads HTTPS_PROXY/https_proxy, NO_PROXY and
// BRIGHTFLOW_CA_FILE. Proxy credentials may be given in the proxy URL.
func NetworkFromEnvironment() (NetworkOptions, error) {
	var opts NetworkOptions
	raw := os.Getenv("HTTPS_PROXY")
	if raw == "" {
		raw = os.Getenv("https_proxy")
	}
	if raw != "" {
		proxy, err := url.Parse(raw)
		if err != nil || (proxy.Scheme != "http" && proxy.Scheme != "https") || proxy.Hostname() == "" {
			return opts, errors.New("HTTPS_PROXY must be an http:// or https:// URL")
		}
		port := proxy.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[proxy.Scheme]
		}
		opts.ProxyAddress = net.JoinHostPort(proxy.Hostname(), port)
		opts.Proxy = http.ProxyFromEnvironment
	}
	if path := os.Getenv("BRIGHTFLOW_CA_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return opts, fmt.Errorf("read BRIGHTFLOW_CA_FILE: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(data) {
			return opts, errors.New("BRIGHTFLOW_CA_FILE contains no PEM certificates")
		}
		opts.RootCAs = pool
	}
	return opts, nil
}

// NewNetworkClient builds a client for the given network options.
func NewNetworkClient(opts NetworkOptions) *Client {
	dial := dialerFor(opts.ProxyAddress)
	return NewClient(&http.Transport{
		Proxy: opts.Proxy, DialContext: dial, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 5 * time.Second,
		TLSClientConfig: &tls.Config{RootCAs: opts.RootCAs, MinVersion: tls.VersionTLS12},
		MaxIdleConns:    32, MaxIdleConnsPerHost: 4, IdleConnTimeout: 60 * time.Second,
	})
}

// dialerFor allows the configured proxy address and otherwise only public addresses on port 443.
func dialerFor(proxyAddress string) func(context.Context, string, string) (net.Conn, error) {
	if proxyAddress == "" {
		return dialPublic
	}
	proxy := strings.ToLower(proxyAddress)
	direct := net.Dialer{Timeout: 4 * time.Second}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		// The proxy resolves and connects to Jira; TLS to Jira is still verified end to end.
		if strings.ToLower(address) == proxy {
			return direct.DialContext(ctx, network, address)
		}
		return dialPublic(ctx, network, address)
	}
}
