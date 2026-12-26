// Package ai calls hosted large language model APIs with a customer's own API
// key: Anthropic (Claude), OpenAI and Google Gemini (ADR 0028).
//
// Requests go through the caller's HTTP client, which in BrightFlow is the
// shared outbound transport (public addresses only, verified TLS, corporate
// proxy and extra CAs). Errors carry a stable code and never the response body
// or the key.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Providers.
const (
	Anthropic = "anthropic"
	OpenAI    = "openai"
	Gemini    = "gemini"
)

// Providers lists the supported providers in display order.
var Providers = []string{Anthropic, OpenAI, Gemini}

// Suggested are well-known models offered before the provider's own list is
// loaded. Any model the key can use may be entered.
var Suggested = map[string][]string{
	Anthropic: {"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2"},
	OpenAI:    {"gpt-4.1", "gpt-4.1-mini", "gpt-4o", "gpt-4o-mini"},
	Gemini:    {"gemini-2.5-pro", "gemini-2.5-flash", "gemini-2.5-flash-lite"},
}

// Default is the model chosen when a provider is selected.
var Default = map[string]string{Anthropic: "claude-opus-5-5", OpenAI: "gpt-4.1", Gemini: "gemini-2.5-flash"}

// Limits.
const (
	MaxPrompt        = 100_000 // characters
	MaxSystem        = 20_000  // characters
	DefaultMaxTokens = 4096
	MaxMaxTokens     = 16_000
	DefaultTimeout   = 50 * time.Second
	maxResponse      = 4 << 20
	maxKey           = 512
)

// Endpoints. Tests replace the transport, not these.
const (
	anthropicURL = "https://api.anthropic.com/v1"
	openAIURL    = "https://api.openai.com/v1"
	geminiURL    = "https://generativelanguage.googleapis.com/v1beta"
)

// anthropicVersion is the Messages API version header.
const anthropicVersion = "2023-06-01"

var modelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ValidProvider reports a supported provider.
func ValidProvider(p string) bool { return slices.Contains(Providers, p) }

// ValidModel accepts a provider model identifier. Gemini's "models/" prefix
// is removed.
func ValidModel(model string) (string, bool) {
	model = strings.TrimPrefix(strings.TrimSpace(model), "models/")
	return model, modelPattern.MatchString(model)
}

// ValidKey accepts printable ASCII without spaces.
func ValidKey(key string) bool {
	if len(key) < 8 || len(key) > maxKey {
		return false
	}
	for _, r := range key {
		if r <= ' ' || r > '~' {
			return false
		}
	}
	return true
}

// Hint is the part of a key shown after it is stored.
func Hint(key string) string {
	if len(key) <= 8 {
		return "…"
	}
	return "…" + key[len(key)-4:]
}

// Request is one prompt.
type Request struct {
	Model     string
	System    string
	Prompt    string
	MaxTokens int
}

// Response is the model's answer and the provider's token count.
type Response struct {
	Text         string `json:"text"`
	Model        string `json:"model"`
	StopReason   string `json:"stopReason"`
	InputTokens  int    `json:"inputTokens"`
	OutputTokens int    `json:"outputTokens"`
}

// Error is a failed call. Code is a stable API error code.
type Error struct {
	Code       string
	Status     int
	RetryAfter time.Duration
	// Retryable means a later attempt may succeed.
	Retryable bool
}

func (e *Error) Error() string { return e.Code }

func failure(code string, status int, retryable bool) *Error {
	return &Error{Code: code, Status: status, Retryable: retryable}
}

// Client calls the providers.
type Client struct{ http *http.Client }

// New uses the given client's transport without following redirects.
func New(client *http.Client) *Client {
	if client == nil {
		client = http.DefaultClient
	}
	return &Client{http: &http.Client{
		Transport:     client.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Complete sends one prompt.
func (c *Client) Complete(ctx context.Context, provider, key string, r Request) (Response, error) {
	model, ok := ValidModel(r.Model)
	if !ok {
		return Response{}, failure("ai_invalid_model", 0, false)
	}
	if strings.TrimSpace(r.Prompt) == "" || utf8.RuneCountInString(r.Prompt) > MaxPrompt {
		return Response{}, failure("ai_invalid_prompt", 0, false)
	}
	if utf8.RuneCountInString(r.System) > MaxSystem {
		return Response{}, failure("ai_invalid_system_prompt", 0, false)
	}
	if r.MaxTokens <= 0 {
		r.MaxTokens = DefaultMaxTokens
	}
	r.MaxTokens = min(r.MaxTokens, MaxMaxTokens)
	r.Model = model
	switch provider {
	case Anthropic:
		return c.anthropic(ctx, key, r)
	case OpenAI:
		return c.openAI(ctx, key, r)
	case Gemini:
		return c.gemini(ctx, key, r)
	}
	return Response{}, failure("ai_invalid_provider", 0, false)
}

// Models lists the models the key can use, sorted.
func (c *Client) Models(ctx context.Context, provider, key string) ([]string, error) {
	var names []string
	switch provider {
	case Anthropic:
		var out struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := c.do(ctx, http.MethodGet, anthropicURL+"/models?limit=1000", anthropicHeaders(key), nil, &out); err != nil {
			return nil, err
		}
		for _, m := range out.Data {
			names = append(names, m.ID)
		}
	case OpenAI:
		var out struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := c.do(ctx, http.MethodGet, openAIURL+"/models", bearer(key), nil, &out); err != nil {
			return nil, err
		}
		for _, m := range out.Data {
			names = append(names, m.ID)
		}
	case Gemini:
		var out struct {
			Models []struct {
				Name    string   `json:"name"`
				Methods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
		}
		if err := c.do(ctx, http.MethodGet, geminiURL+"/models?pageSize=1000", googleKey(key), nil, &out); err != nil {
			return nil, err
		}
		for _, m := range out.Models {
			if len(m.Methods) == 0 || slices.Contains(m.Methods, "generateContent") {
				names = append(names, strings.TrimPrefix(m.Name, "models/"))
			}
		}
	default:
		return nil, failure("ai_invalid_provider", 0, false)
	}
	names = slices.DeleteFunc(names, func(name string) bool { _, ok := ValidModel(name); return !ok })
	slices.Sort(names)
	return slices.Compact(names), nil
}

func anthropicHeaders(key string) http.Header {
	return http.Header{"X-Api-Key": {key}, "Anthropic-Version": {anthropicVersion}}
}
func bearer(key string) http.Header    { return http.Header{"Authorization": {"Bearer " + key}} }
func googleKey(key string) http.Header { return http.Header{"X-Goog-Api-Key": {key}} }

func (c *Client) anthropic(ctx context.Context, key string, r Request) (Response, error) {
	body := map[string]any{
		"model": r.Model, "max_tokens": r.MaxTokens,
		"messages": []map[string]any{{"role": "user", "content": r.Prompt}},
	}
	if r.System != "" {
		body["system"] = r.System
	}
	var out struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			Input         int `json:"input_tokens"`
			Output        int `json:"output_tokens"`
			CacheCreation int `json:"cache_creation_input_tokens"`
			CacheRead     int `json:"cache_read_input_tokens"`
		} `json:"usage"`
	}
	if err := c.do(ctx, http.MethodPost, anthropicURL+"/messages", anthropicHeaders(key), body, &out); err != nil {
		return Response{}, err
	}
	var text strings.Builder
	for _, block := range out.Content {
		// Thinking blocks are not part of the answer.
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	return Response{
		Text: text.String(), Model: or(out.Model, r.Model), StopReason: out.StopReason,
		InputTokens:  out.Usage.Input + out.Usage.CacheCreation + out.Usage.CacheRead,
		OutputTokens: out.Usage.Output,
	}, nil
}

func (c *Client) openAI(ctx context.Context, key string, r Request) (Response, error) {
	messages := []map[string]any{}
	if r.System != "" {
		messages = append(messages, map[string]any{"role": "system", "content": r.System})
	}
	messages = append(messages, map[string]any{"role": "user", "content": r.Prompt})
	body := map[string]any{"model": r.Model, "messages": messages, "max_completion_tokens": r.MaxTokens}
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content *string `json:"content"`
				Refusal *string `json:"refusal"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := c.do(ctx, http.MethodPost, openAIURL+"/chat/completions", bearer(key), body, &out); err != nil {
		return Response{}, err
	}
	response := Response{Model: or(out.Model, r.Model), InputTokens: out.Usage.Prompt, OutputTokens: out.Usage.Completion}
	if len(out.Choices) > 0 {
		choice := out.Choices[0]
		response.StopReason = choice.FinishReason
		switch {
		case choice.Message.Content != nil:
			response.Text = *choice.Message.Content
		case choice.Message.Refusal != nil:
			response.Text, response.StopReason = *choice.Message.Refusal, "refusal"
		}
	}
	return response, nil
}

func (c *Client) gemini(ctx context.Context, key string, r Request) (Response, error) {
	body := map[string]any{
		"contents":         []map[string]any{{"role": "user", "parts": []map[string]any{{"text": r.Prompt}}}},
		"generationConfig": map[string]any{"maxOutputTokens": r.MaxTokens},
	}
	if r.System != "" {
		body["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": r.System}}}
	}
	var out struct {
		ModelVersion string `json:"modelVersion"`
		Candidates   []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		Usage struct {
			Prompt     int `json:"promptTokenCount"`
			Candidates int `json:"candidatesTokenCount"`
			Thoughts   int `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	target := geminiURL + "/models/" + url.PathEscape(r.Model) + ":generateContent"
	if err := c.do(ctx, http.MethodPost, target, googleKey(key), body, &out); err != nil {
		return Response{}, err
	}
	response := Response{
		Model: or(out.ModelVersion, r.Model), InputTokens: out.Usage.Prompt,
		OutputTokens: out.Usage.Candidates + out.Usage.Thoughts,
	}
	if len(out.Candidates) > 0 {
		var text strings.Builder
		for _, part := range out.Candidates[0].Content.Parts {
			if !part.Thought {
				text.WriteString(part.Text)
			}
		}
		response.Text, response.StopReason = text.String(), out.Candidates[0].FinishReason
	}
	return response, nil
}

func or(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// do sends one JSON request. Requests are never repeated here; the workflow
// engine decides about retries.
func (c *Client) do(ctx context.Context, method, target string, headers http.Header, body any, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return failure("ai_invalid_request", 0, false)
	}
	for name, values := range headers {
		req.Header[http.CanonicalHeaderKey(name)] = values
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return failure("ai_timeout", 0, true)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return failure("ai_provider_unreachable", 0, true)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return failure("ai_provider_unreachable", res.StatusCode, true)
	}
	if len(data) > maxResponse {
		return failure("ai_response_too_large", res.StatusCode, false)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return statusError(res, data)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return failure("ai_invalid_response", res.StatusCode, false)
	}
	return nil
}

// statusError maps a provider error. Only the provider's error type is
// inspected; its message may quote request content.
func statusError(res *http.Response, data []byte) error {
	var detail struct {
		Error json.RawMessage `json:"error"`
		Type  string          `json:"type"`
	}
	_ = json.Unmarshal(data, &detail)
	var inner struct {
		Type   string `json:"type"`
		Code   any    `json:"code"`
		Status string `json:"status"`
	}
	_ = json.Unmarshal(detail.Error, &inner)
	kind := strings.ToLower(fmt.Sprint(inner.Type, " ", inner.Code, " ", inner.Status))
	status := res.StatusCode
	switch {
	case status == 401:
		return failure("ai_authentication_failed", status, false)
	case status == 403:
		return failure("ai_permission_denied", status, false)
	case status == 404:
		return failure("ai_model_not_found", status, false)
	case status == 402 || strings.Contains(kind, "insufficient_quota") || strings.Contains(kind, "billing"):
		return failure("ai_quota_exceeded", status, false)
	case status == 429:
		e := failure("ai_rate_limited", status, true)
		e.RetryAfter = retryAfter(res.Header.Get("Retry-After"))
		return e
	case status == 408 || status == 529 || status >= 500:
		return failure("ai_provider_unavailable", status, true)
	case status == 413:
		return failure("ai_prompt_too_large", status, false)
	default:
		return failure("ai_request_rejected", status, false)
	}
}

func retryAfter(value string) time.Duration {
	if seconds, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32); err == nil {
		return min(time.Duration(seconds)*time.Second, time.Hour)
	}
	if date, err := http.ParseTime(value); err == nil {
		return min(max(time.Until(date), 0), time.Hour)
	}
	return 0
}
