package jira

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// testCA issues a certificate for the Atlassian API host, as a TLS-inspecting proxy would.
func testCA(t *testing.T) (*x509.CertPool, tls.Certificate) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Corporate CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true,
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{"api.atlassian.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return pool, tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

func TestProxyAndCustomCA(t *testing.T) {
	pool, cert := testCA(t)
	jiraServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ex/jira/"+testCloud+"/rest/api/3/myself" {
			w.WriteHeader(404)
			return
		}
		io.WriteString(w, `{"accountId":"svc","displayName":"Service","timeZone":"UTC"}`)
	}))
	jiraServer.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	jiraServer.StartTLS()
	defer jiraServer.Close()

	var mu sync.Mutex
	var tunnels []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("bf:proxy-pass"))
		if r.Method != http.MethodConnect || r.Header.Get("Proxy-Authorization") != want {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		mu.Lock()
		tunnels = append(tunnels, r.Host)
		mu.Unlock()
		upstream, err := net.Dial("tcp", jiraServer.Listener.Addr().String())
		if err != nil {
			w.WriteHeader(502)
			return
		}
		w.WriteHeader(200)
		conn, buffered, _ := w.(http.Hijacker).Hijack()
		go func() { io.Copy(upstream, buffered); upstream.Close() }()
		io.Copy(conn, upstream)
		conn.Close()
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	proxyURL.User = url.UserPassword("bf", "proxy-pass")
	address := proxyURL.Host
	config := Config{AuthType: ServiceAccount, CloudID: testCloud}
	auth := StaticAuth{Config: config, Token: "token-0001"}
	ctx := context.Background()

	client := NewNetworkClient(NetworkOptions{Proxy: http.ProxyURL(proxyURL), ProxyAddress: address, RootCAs: pool})
	data, err := client.Test(ctx, config, auth)
	if err != nil || !strings.Contains(string(data), `"accountId":"svc"`) {
		t.Fatalf("request through the proxy failed: %v %s", err, data)
	}
	if len(tunnels) != 1 || tunnels[0] != "api.atlassian.com:443" {
		t.Fatalf("unexpected tunnels %v", tunnels)
	}
	// Certificates are always verified: without the corporate CA the request fails.
	if _, err := NewNetworkClient(NetworkOptions{Proxy: http.ProxyURL(proxyURL), ProxyAddress: address}).Test(ctx, config, auth); err == nil {
		t.Fatal("a certificate from an untrusted CA was accepted")
	}
	// Only the proxy may be private; other local addresses stay blocked.
	dial := dialerFor(address)
	if conn, err := dial(ctx, "tcp", jiraServer.Listener.Addr().String()); err == nil {
		conn.Close()
		t.Fatal("dialer reached a private address that is not the proxy")
	}
	if conn, err := dial(ctx, "tcp", address); err != nil {
		t.Fatalf("dialer refused the configured proxy: %v", err)
	} else {
		conn.Close()
	}
}

const testCloud = "4af75a2c-00c3-4f2c-a627-2514fcb6cfa1"

func TestNetworkFromEnvironment(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://user:secret@proxy.corp.example:3128")
	t.Setenv("BRIGHTFLOW_CA_FILE", "")
	opts, err := NetworkFromEnvironment()
	if err != nil || opts.ProxyAddress != "proxy.corp.example:3128" || opts.Proxy == nil {
		t.Fatalf("unexpected options %+v %v", opts, err)
	}
	t.Setenv("HTTPS_PROXY", "socks5://proxy:1080")
	if _, err := NetworkFromEnvironment(); err == nil {
		t.Fatal("unsupported proxy scheme accepted")
	}
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("BRIGHTFLOW_CA_FILE", t.TempDir()+"/missing.pem")
	if _, err := NetworkFromEnvironment(); err == nil {
		t.Fatal("missing CA file accepted")
	}
}
