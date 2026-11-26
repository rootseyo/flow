// Package rest is the JSON-over-HTTPS client shared by the Confluence and
// Gmail connectors. Errors are classified for the core and never carry
// response bodies, which may contain customer data.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

const maxResponse = 4 << 20

// Error is a failed request.
type Error struct {
	Status          int
	RetryAfterValue string
	// Uncertain is set when a write may have been applied.
	Uncertain bool
}

func (e *Error) Error() string { return fmt.Sprintf("request failed (status %d)", e.Status) }

func (e *Error) Class() connector.ErrorClass {
	switch {
	case e.Status == 0:
		return connector.ErrUnreachable
	case e.Status == 401:
		return connector.ErrAuthentication
	case e.Status == 403:
		return connector.ErrPermission
	case e.Status == 429:
		return connector.ErrRateLimited
	case e.Status >= 400 && e.Status < 500:
		return connector.ErrInvalidRequest
	default:
		return connector.ErrRemote
	}
}

func (e *Error) RetryAfter() time.Duration {
	if seconds, err := strconv.ParseUint(e.RetryAfterValue, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(e.RetryAfterValue); err == nil {
		return max(time.Until(date), 0)
	}
	return 0
}

// HTTPStatus and IsUncertain let the core map errors without importing this package.
func (e *Error) HTTPStatus() int   { return e.Status }
func (e *Error) IsUncertain() bool { return e.Uncertain }

// Call sends a JSON request. A rejected token is discarded once and reads are
// retried with a new one; writes are never repeated.
func Call(ctx context.Context, client *http.Client, auth connector.AuthProvider, method, target string, body any, write bool) (json.RawMessage, error) {
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		result, err := send(ctx, client, auth, method, target, data, body != nil, write)
		var failure *Error
		if errors.As(err, &failure) && failure.Status == 401 && attempt == 0 {
			if invalidateErr := auth.Invalidate(ctx); invalidateErr != nil {
				return nil, invalidateErr
			}
			if !write {
				continue
			}
		}
		return result, err
	}
}

func send(ctx context.Context, client *http.Client, auth connector.AuthProvider, method, target string, data []byte, hasBody, write bool) (json.RawMessage, error) {
	var payload io.Reader
	if hasBody {
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := auth.Authorize(ctx, req); err != nil {
		return nil, err
	}
	if write {
		req.GetBody = nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &Error{Uncertain: write}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponse))
		return nil, &Error{Status: resp.StatusCode, RetryAfterValue: resp.Header.Get("Retry-After"), Uncertain: write && resp.StatusCode >= 500}
	}
	if resp.StatusCode == http.StatusNoContent {
		return json.RawMessage("{}"), nil
	}
	result, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(result) > maxResponse || !json.Valid(result) {
		return nil, &Error{Status: resp.StatusCode, Uncertain: write}
	}
	return result, nil
}

// InputError is invalid input detected before any request was sent.
type InputError string

func (e InputError) Error() string { return string(e) }

// InputCode lets the core recognise input errors without importing this package.
func (e InputError) InputCode() string { return string(e) }
