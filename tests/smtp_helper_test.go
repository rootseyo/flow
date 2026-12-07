package tests

import (
	"bufio"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeSMTP accepts mail on loopback without TLS and serves the newest link per
// recipient at GET /last?to=<address> and the newest sign-in code at
// GET /code?to=<address>, for browser tests.
type fakeSMTP struct {
	addr  string
	inbox *httptest.Server
	mu    sync.Mutex
	links map[string]string
	codes map[string]string
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{addr: l.Addr().String(), links: map[string]string{}, codes: map[string]string{}}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	f.inbox = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/code" {
			w.Write([]byte(f.codes[r.URL.Query().Get("to")]))
			return
		}
		w.Write([]byte(f.links[r.URL.Query().Get("to")]))
	}))
	t.Cleanup(f.inbox.Close)
	return f
}

func (f *fakeSMTP) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	say := func(line string) { conn.Write([]byte(line + "\r\n")) }
	say("220 fake ESMTP")
	var to string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250 fake")
		case strings.HasPrefix(cmd, "MAIL FROM"):
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO"):
			to = strings.Trim(strings.TrimSpace(line)[len("RCPT TO:"):], "<> ")
			say("250 ok")
		case cmd == "DATA":
			say("354 go ahead")
			var body strings.Builder
			inBody := false
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				if inBody {
					body.WriteString(strings.TrimSpace(l))
				} else if l == "\r\n" {
					inBody = true
				}
			}
			text, _ := base64.StdEncoding.DecodeString(body.String())
			f.mu.Lock()
			if link := linkPattern.FindString(string(text)); link != "" {
				f.links[strings.ToLower(to)] = link
			} else if code := codePattern.FindString(string(text)); code != "" {
				f.codes[strings.ToLower(to)] = code
			}
			f.mu.Unlock()
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}
