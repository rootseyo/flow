package connection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
)

// Atlassian's personal data reporting API for OAuth 2.0 (3LO) apps:
// https://developer.atlassian.com/cloud/jira/software/user-privacy-developer-guide/
const (
	atlassianReportAccounts = "https://api.atlassian.com/app/report-accounts/"
	// MaxReportedAccounts is the documented limit per request.
	MaxReportedAccounts = 90
)

// ErrNoReportingConnection means no Jira Cloud connection is authorized
// through BrightFlow's Atlassian app, so nothing can sign the report.
var ErrNoReportingConnection = errors.New("no Jira Cloud connection can report personal data")

// ReportedAccount is an account whose personal data BrightFlow stores.
// UpdatedAt is when the oldest stored piece was read from Atlassian.
type ReportedAccount struct {
	AccountID string    `json:"accountId"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ReportAnswer lists what Atlassian asks for: "closed" or "updated" per account.
type ReportAnswer struct {
	Statuses map[string]string
	// CyclePeriod is the unparsed Cycle-Period header, empty when absent.
	CyclePeriod string
}

// ReportError is a refused or failed report. It holds no account and no token.
type ReportError struct {
	Status     int
	Type       string
	RetryAfter time.Duration
}

func (e *ReportError) Error() string {
	return fmt.Sprintf("personal data report failed (status %d)", e.Status)
}

// ReportAccounts sends one report. Atlassian accepts the grant of any user of
// the app and recommends the app owner's, which ReportConnection selects.
func (s *Service) ReportAccounts(ctx context.Context, accounts []ReportedAccount) (ReportAnswer, error) {
	if len(accounts) == 0 || len(accounts) > MaxReportedAccounts {
		return ReportAnswer{}, errors.New("a report holds 1 to 90 accounts")
	}
	body, err := json.Marshal(map[string]any{"accounts": accounts})
	if err != nil {
		return ReportAnswer{}, err
	}
	ids, err := dbsql.New(s.pool).ReportingConnections(ctx, s.ReportConnection)
	if err != nil {
		return ReportAnswer{}, err
	}
	if s.ReportConnection != "" && (len(ids) == 0 || ids[0] != s.ReportConnection) {
		slog.Warn("BRIGHTFLOW_ATLASSIAN_REPORT_CONNECTION is not an authorized Jira Cloud connection")
	}
	err = ErrNoReportingConnection
	for _, id := range ids {
		rt, resolveErr := s.Resolve(ctx, id)
		if resolveErr != nil {
			err = resolveErr
			continue
		}
		// A rejected token is renewed once; then the next connection is tried.
		for range 2 {
			var answer ReportAnswer
			if answer, err = s.reportWith(ctx, rt, body); err == nil {
				return answer, nil
			}
			var refused *ReportError
			if !errors.As(err, &refused) {
				break // No access token: this grant no longer works.
			}
			if refused.Status != http.StatusUnauthorized && refused.Status != http.StatusForbidden {
				return ReportAnswer{}, err
			}
			if refused.Status == http.StatusForbidden || rt.Auth.Invalidate(ctx) != nil {
				break
			}
		}
		if ctx.Err() != nil {
			return ReportAnswer{}, ctx.Err()
		}
	}
	return ReportAnswer{}, err
}

func (s *Service) reportWith(ctx context.Context, rt Runtime, body []byte) (ReportAnswer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, atlassianReportAccounts, bytes.NewReader(body))
	if err != nil {
		return ReportAnswer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if err := rt.Auth.Authorize(ctx, req); err != nil {
		return ReportAnswer{}, err
	}
	resp, err := s.jira.HTTP().Do(req)
	if err != nil {
		return ReportAnswer{}, &ReportError{}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return ReportAnswer{}, &ReportError{}
	}
	answer := ReportAnswer{Statuses: map[string]string{}, CyclePeriod: resp.Header.Get("Cycle-Period")}
	switch resp.StatusCode {
	case http.StatusNoContent:
		return answer, nil
	case http.StatusOK:
		var result struct {
			Accounts []struct {
				AccountID string `json:"accountId"`
				Status    string `json:"status"`
			} `json:"accounts"`
		}
		if json.Unmarshal(data, &result) != nil {
			return ReportAnswer{}, &ReportError{Status: http.StatusBadGateway}
		}
		for _, account := range result.Accounts {
			answer.Statuses[account.AccountID] = account.Status
		}
		return answer, nil
	}
	failure := &ReportError{Status: resp.StatusCode}
	var detail struct {
		ErrorType string `json:"errorType"`
	}
	if json.Unmarshal(data, &detail) == nil && len(detail.ErrorType) <= 100 {
		failure.Type = detail.ErrorType
	}
	if seconds, err := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 31); err == nil {
		failure.RetryAfter = time.Duration(seconds) * time.Second
	}
	return ReportAnswer{}, failure
}
