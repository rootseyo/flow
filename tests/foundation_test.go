// Package tests exercises the foundation using a disposable real PostgreSQL cluster.
package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/web"
	"github.com/jackc/pgx/v5/pgxpool"
)

var pgBin = flag.String("pg-bin", "", "Directory containing initdb and pg_ctl")
var browserChannel = flag.String("browser-channel", "", "Installed Playwright browser channel (e.g. chrome)")
var browser = flag.Bool("browser", false, "Run Playwright against the temporary cluster")

func cluster(t *testing.T) (*pgxpool.Pool, func()) {
	t.Helper()
	if *pgBin == "" {
		t.Skip("supply -pg-bin to initialize a dedicated PostgreSQL cluster")
	}
	// A short socket path also works on macOS (104 byte sockaddr_un).
	dir, err := os.MkdirTemp("/tmp", "bfpg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(*pgBin, name), args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	data := filepath.Join(dir, "data")
	run("initdb", "-D", data, "-U", "bf", "-A", "trust", "--locale=C", "-E", "UTF8")
	conf, err := os.OpenFile(filepath.Join(data, "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conf, "\nlisten_addresses=''\nunix_socket_directories='%s'\n", dir)
	conf.Close()
	run("pg_ctl", "-D", data, "-l", filepath.Join(dir, "postgres.log"), "-w", "start")
	t.Cleanup(func() { run("pg_ctl", "-D", data, "-m", "fast", "-w", "stop") })
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, "postgresql://bf@/postgres?host="+url.QueryEscape(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	for _, stmt := range []string{"CREATE ROLE brightflow LOGIN", "CREATE DATABASE brightflow OWNER brightflow"} {
		if _, err = admin.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	p, err := pgxpool.New(ctx, "postgresql://brightflow@/brightflow?host="+url.QueryEscape(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p, func() {
		run("pg_ctl", "-D", data, "-l", filepath.Join(dir, "postgres.log"), "-m", "fast", "-w", "restart")
		p.Reset()
	}
}

func TestFoundation(t *testing.T) {
	p, restart := cluster(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ready := make(chan error, 2)
	for range 2 {
		go func() { ready <- database.Migrate(ctx, p) }()
	}
	for range 2 {
		if err := <-ready; err != nil {
			t.Fatal(err)
		}
	}
	newServer := func() *httptest.Server {
		return httptest.NewServer(server.New(auth.NewStore(p), web.Assets(), false, nil, nil, nil))
	}
	srv := newServer()
	defer func() { srv.Close() }()
	request := func(method, path string, data any, cookie *http.Cookie, origin string) (int, string, []*http.Cookie, error) {
		body, err := json.Marshal(data)
		if err != nil {
			return 0, "", nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			return 0, "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, "", nil, err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return res.StatusCode, string(b), res.Cookies(), err
	}
	check := func(method, path string, data any, cookie *http.Cookie, origin string, want int) (string, []*http.Cookie) {
		t.Helper()
		code, body, cookies, err := request(method, path, data, cookie, origin)
		if err != nil || code != want {
			t.Fatalf("%s %s: got %d want %d (%v) %s", method, path, code, want, err, body)
		}
		return body, cookies
	}
	html, _ := check("GET", "/", nil, nil, "", 200)
	if !strings.Contains(html, "/assets/") {
		t.Fatal("missing embedded assets")
	}
	check("GET", "/readyz", nil, nil, "", 200)
	for path, title := range map[string]string{
		"/terms": "이용약관", "/privacy": "개인정보 처리방침",
		"/atlassian/terms": "for Atlassian: Terms of Service", "/atlassian/privacy": "for Atlassian: Privacy Policy",
		"/atlassian/ko/terms": "Atlassian 연동 이용약관", "/atlassian/ko/privacy": "Atlassian 연동 개인정보 처리방침",
	} {
		if page, _ := check("GET", path, nil, nil, "", 200); !strings.Contains(page, "<title>BrightFlow "+title+"</title>") {
			t.Fatalf("%s: unexpected page", path)
		}
	}
	for _, file := range []string{"/legal.css", "/favicon.ico", "/icon.svg", "/apple-touch-icon.png", "/manifest.webmanifest", "/og-image.png", "/robots.txt", "/sitemap.xml"} {
		check("GET", file, nil, nil, "", 200)
	}
	check("GET", "/terms.html", nil, nil, "", 404)
	check("GET", "/api/v1/auth/me", nil, nil, "", 401)
	input := map[string]string{"email": "admin@example.com", "password": rand.Text()}
	store := auth.NewStore(p)
	if err := store.CreateAccount(ctx, input["email"], input["password"], "Engineering", "Asia/Seoul"); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAccount(ctx, "Admin@Example.com", rand.Text(), "Other", "UTC"); err == nil {
		t.Fatal("an email address must belong to one account")
	}
	// Cross-origin form posts are refused before any handler runs.
	check("POST", "/api/v1/auth/login", input, nil, "https://other.example", 403)
	// Without an account service only sign-in to existing accounts is offered.
	if body, _ := check("GET", "/api/v1/auth/options", nil, nil, "", 200); !strings.Contains(body, `"signup":false`) {
		t.Fatalf("options without account service: %s", body)
	}
	check("POST", "/api/v1/setup", input, nil, "", 404)
	check("POST", "/api/v1/auth/login", map[string]string{"email": input["email"], "password": "incorrect"}, nil, "", 401)
	creds := map[string]string{"email": input["email"], "password": input["password"]}
	_, cookies := check("POST", "/api/v1/auth/login", creds, nil, "", 204)
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("invalid session cookie")
	}
	srv.Close()
	restart()
	srv = newServer()
	me, _ := check("GET", "/api/v1/auth/me", nil, cookies[0], "", 200)
	if !strings.Contains(me, "Administrator") || !strings.Contains(me, "Engineering") {
		t.Fatal("workspace identity lost")
	}
	check("POST", "/api/v1/auth/logout", nil, cookies[0], "", 204)
	check("GET", "/api/v1/auth/me", nil, cookies[0], "", 401)
	_, cookies = check("POST", "/api/v1/auth/login", creds, nil, "", 204)
	if _, err := p.Exec(ctx, "UPDATE sessions SET expires_at=now()-interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	check("GET", "/api/v1/auth/me", nil, cookies[0], "", 401)
	worker, err := queue.New(p, queue.Config{Workers: 2, Workflows: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer worker.Stop(ctx)
	for deadline := time.Now().Add(15 * time.Second); ; {
		var done bool
		if err = p.QueryRow(ctx, "SELECT NOT EXISTS (SELECT 1 FROM sessions) AND EXISTS(SELECT 1 FROM river_job WHERE kind='session.cleanup' AND state='completed')").Scan(&done); err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("River cleanup did not finish")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
func TestBrowser(t *testing.T) {
	if !*browser {
		t.Skip("supply -browser to exercise sign-up in Chromium")
	}
	p, _ := cluster(t)
	addr, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := addr.Addr().String()
	addr.Close()
	binary, err := filepath.Abs("../bin/brightflow")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", p.Config().ConnString())
	t.Setenv("BRIGHTFLOW_ADDR", host)
	t.Setenv("BRIGHTFLOW_SECURE_COOKIE", "false")
	smtp := startFakeSMTP(t)
	smtpHost, smtpPort, _ := net.SplitHostPort(smtp.addr)
	for k, v := range map[string]string{
		"BRIGHTFLOW_PUBLIC_URL": "http://" + host, "BRIGHTFLOW_SMTP_HOST": smtpHost, "BRIGHTFLOW_SMTP_PORT": smtpPort,
		"BRIGHTFLOW_MAIL_FROM": "BrightFlow <noreply@example.test>",
		"BRIGHTFLOW_TERMS_URL": "https://example.test/terms", "BRIGHTFLOW_PRIVACY_URL": "https://example.test/privacy",
		"BRIGHTFLOW_TERMS_VERSION": "2026-11", "BRIGHTFLOW_PRIVACY_VERSION": "2026-11",
	} {
		t.Setenv(k, v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	app := exec.CommandContext(ctx, binary, "serve")
	var logs bytes.Buffer
	app.Stdout = &logs
	app.Stderr = &logs
	if err := app.Start(); err != nil {
		t.Fatalf("build bin/brightflow before running Playwright: %v", err)
	}
	defer func() {
		_ = app.Process.Signal(syscall.SIGTERM)
		if err := app.Wait(); err != nil {
			t.Errorf("shutdown: %v: %s", err, logs.String())
		}
	}()
	for deadline := time.Now().Add(15 * time.Second); ; {
		if err := exec.CommandContext(ctx, binary, "healthcheck").Run(); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("application failed its readiness check")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if *browserChannel != "" {
		t.Setenv("BRIGHTFLOW_BROWSER_CHANNEL", *browserChannel)
	}
	cmd := exec.CommandContext(ctx, "npm", "run", "test:e2e", "--", "signup.spec.ts", "invite.spec.ts")
	cmd.Dir = "../web"
	cmd.Env = append(os.Environ(), "BRIGHTFLOW_TEST_URL=http://"+host, "BRIGHTFLOW_TEST_INBOX="+smtp.inbox.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Log(string(out))
}
