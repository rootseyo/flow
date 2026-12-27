package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type rewrite struct {
	target *url.URL
	inner  http.RoundTripper
}

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("X-Test-Host", req.URL.Host)
	clone.URL.Scheme, clone.URL.Host = r.target.Scheme, r.target.Host
	return r.inner.RoundTrip(clone)
}

type seen struct {
	host, path, query string
	header            http.Header
	body              map[string]any
}

func fake(t *testing.T, status int, reply string, record *seen) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		record.host, record.path, record.query, record.header = r.Header.Get("X-Test-Host"), r.URL.Path, r.URL.RawQuery, r.Header.Clone()
		record.body = nil
		_ = json.Unmarshal(data, &record.body)
		if status == 429 {
			w.Header().Set("Retry-After", "7")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	return New(&http.Client{Transport: rewrite{target, http.DefaultTransport}})
}

func TestAnthropic(t *testing.T) {
	var got seen
	c := fake(t, 200, `{"model":"claude-opus-5-5","content":[{"type":"thinking","thinking":""},{"type":"text","text":"Hello"},{"type":"text","text":" there"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"cache_read_input_tokens":5,"output_tokens":3}}`, &got)
	out, err := c.Complete(context.Background(), Anthropic, "sk-ant-test-key", Request{Model: "claude-opus-5-5", System: "Be brief", Prompt: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "Hello there" || out.InputTokens != 15 || out.OutputTokens != 3 || out.StopReason != "end_turn" {
		t.Fatalf("unexpected response %+v", out)
	}
	if got.host != "api.anthropic.com" || got.path != "/v1/messages" || got.header.Get("X-Api-Key") != "sk-ant-test-key" || got.header.Get("Anthropic-Version") != anthropicVersion {
		t.Fatalf("unexpected request %+v", got)
	}
	if got.body["system"] != "Be brief" || got.body["max_tokens"] != float64(DefaultMaxTokens) {
		t.Fatalf("unexpected body %v", got.body)
	}
	if _, sent := got.body["temperature"]; sent {
		t.Fatal("temperature must not be sent")
	}
}

func TestOpenAI(t *testing.T) {
	var got seen
	c := fake(t, 200, `{"model":"gpt-4.1","choices":[{"message":{"content":"Bonjour"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`, &got)
	out, err := c.Complete(context.Background(), OpenAI, "sk-openai-key", Request{Model: "gpt-4.1", System: "French", Prompt: "Hello", MaxTokens: 99_999})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "Bonjour" || out.InputTokens != 8 || out.OutputTokens != 2 {
		t.Fatalf("unexpected response %+v", out)
	}
	if got.host != "api.openai.com" || got.path != "/v1/chat/completions" || got.header.Get("Authorization") != "Bearer sk-openai-key" {
		t.Fatalf("unexpected request %+v", got)
	}
	if got.body["max_completion_tokens"] != float64(MaxMaxTokens) || len(got.body["messages"].([]any)) != 2 {
		t.Fatalf("unexpected body %v", got.body)
	}
}

func TestGemini(t *testing.T) {
	var got seen
	c := fake(t, 200, `{"modelVersion":"gemini-2.5-flash","candidates":[{"content":{"parts":[{"text":"plan","thought":true},{"text":"Answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":1,"thoughtsTokenCount":6}}`, &got)
	out, err := c.Complete(context.Background(), Gemini, "AIza-test-key", Request{Model: "models/gemini-2.5-flash", Prompt: "Q"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "Answer" || out.OutputTokens != 7 || out.StopReason != "STOP" {
		t.Fatalf("unexpected response %+v", out)
	}
	if got.host != "generativelanguage.googleapis.com" || got.path != "/v1beta/models/gemini-2.5-flash:generateContent" || got.header.Get("X-Goog-Api-Key") != "AIza-test-key" {
		t.Fatalf("unexpected request %+v", got)
	}
}

func TestModels(t *testing.T) {
	var got seen
	c := fake(t, 200, `{"models":[{"name":"models/gemini-2.5-pro","supportedGenerationMethods":["generateContent"]},{"name":"models/embedding-001","supportedGenerationMethods":["embedContent"]},{"name":"models/gemini-2.5-flash"}]}`, &got)
	names, err := c.Models(context.Background(), Gemini, "AIza-test-key")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "gemini-2.5-flash,gemini-2.5-pro" {
		t.Fatalf("unexpected models %v", names)
	}
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		status    int
		body      string
		code      string
		retryable bool
	}{
		{401, `{"error":{"type":"authentication_error","message":"invalid x-api-key"}}`, "ai_authentication_failed", false},
		{404, `{"error":{"type":"not_found_error"}}`, "ai_model_not_found", false},
		{429, `{"error":{"type":"rate_limit_error"}}`, "ai_rate_limited", true},
		{429, `{"error":{"type":"insufficient_quota","code":"insufficient_quota"}}`, "ai_quota_exceeded", false},
		{529, `{"error":{"type":"overloaded_error"}}`, "ai_provider_unavailable", true},
		{400, `{"error":{"type":"invalid_request_error","message":"secret prompt text"}}`, "ai_request_rejected", false},
	} {
		var got seen
		c := fake(t, tc.status, tc.body, &got)
		_, err := c.Complete(context.Background(), Anthropic, "sk-ant-test-key", Request{Model: "claude-opus-5-5", Prompt: "Hi"})
		var e *Error
		if !errors.As(err, &e) || e.Code != tc.code || e.Retryable != tc.retryable {
			t.Fatalf("status %d: got %v", tc.status, err)
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "sk-ant") {
			t.Fatalf("error leaks content: %v", err)
		}
		if tc.code == "ai_rate_limited" && e.RetryAfter != 7*time.Second {
			t.Fatalf("retry after %v", e.RetryAfter)
		}
	}
}

func TestValidation(t *testing.T) {
	c := New(nil)
	ctx := context.Background()
	for _, r := range []Request{{Model: "../x", Prompt: "hi"}, {Model: "gpt-4.1", Prompt: " "}, {Model: "gpt-4.1", Prompt: strings.Repeat("a", MaxPrompt+1)}} {
		if _, err := c.Complete(ctx, OpenAI, "sk-openai-key", r); err == nil {
			t.Fatalf("accepted %+v", r)
		}
	}
	// Limits count characters, as the API and the editor do.
	offline := New(&http.Client{Transport: refuse{}})
	r := Request{Model: "gpt-4.1", Prompt: strings.Repeat("가", MaxPrompt), System: strings.Repeat("가", MaxSystem)}
	var e *Error
	if _, err := offline.Complete(ctx, OpenAI, "sk-openai-key", r); !errors.As(err, &e) || e.Code != "ai_provider_unreachable" {
		t.Fatalf("Korean text at the limit: %v", err)
	}
	r.System += "가"
	if _, err := offline.Complete(ctx, OpenAI, "sk-openai-key", r); !errors.As(err, &e) || e.Code != "ai_invalid_system_prompt" {
		t.Fatalf("Korean text over the limit: %v", err)
	}
	if ValidKey("short") || ValidKey("has space key") || !ValidKey("sk-ant-api03-abcdef") {
		t.Fatal("key validation")
	}
	if Hint("sk-ant-api03-abcdef") != "…cdef" {
		t.Fatal("hint")
	}
}

type refuse struct{}

func (refuse) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("offline") }
