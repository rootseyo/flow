// Package usage records outbound API requests per connection for the API usage
// dashboard. The figures support capacity planning; they are never used for billing.
package usage

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

const (
	Polling  = "polling"
	Action   = "action"
	Auth     = "auth"
	Test     = "test"
	Metadata = "metadata"
)

// Classify returns the connector error class, or "" for errors that did not come from the remote system.
func Classify(err error) connector.ErrorClass {
	var classified connector.ClassifiedError
	if errors.As(err, &classified) {
		return classified.Class()
	}
	return ""
}

// Record adds one request to the hourly counters. Failures to record are logged, not returned.
func Record(ctx context.Context, q *dbsql.Queries, connectionID, kind string, started time.Time, err error) {
	failed := int64(0)
	if err != nil {
		failed = 1
	}
	limited := int64(0)
	if Classify(err) == connector.ErrRateLimited {
		limited = 1
	}
	if recordErr := q.RecordAPIRequest(context.WithoutCancel(ctx), dbsql.RecordAPIRequestParams{
		ConnectionID: connectionID, Kind: kind, Failures: failed, RateLimited: limited,
		TotalMs: time.Since(started).Milliseconds(),
	}); recordErr != nil {
		slog.Warn("Could not record API usage", "kind", kind)
	}
}

// Status maps an error to a connection status. Errors that say nothing about
// the connection's health return "".
func Status(err error) string {
	switch Classify(err) {
	case connector.ErrAuthentication:
		return "AUTHENTICATION_FAILED"
	case connector.ErrPermission:
		return "PERMISSION_DENIED"
	case connector.ErrRateLimited:
		return "RATE_LIMITED"
	case connector.ErrUnreachable, connector.ErrRemote:
		return "UNREACHABLE"
	}
	return ""
}
