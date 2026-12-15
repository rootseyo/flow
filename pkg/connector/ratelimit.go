package connector

import (
	"context"
	"sync/atomic"
)

// RateLimitError is implemented by rate-limit errors that say which limit
// was reached. Without it, a rate limit pauses the whole connection.
type RateLimitError interface {
	ClassifiedError
	// RateLimitReason is the remote system's name for the limit, or "".
	RateLimitReason() string
	// PausesConnection reports whether every request of the connection must
	// wait (a quota), not only the request that failed (a burst or per-item limit).
	PausesConnection() bool
}

// Feedback collects signals a connector observes while serving requests for
// one unit of work, such as a polling run.
type Feedback struct {
	nearLimit atomic.Bool
}

type feedbackKey struct{}

// WithFeedback returns a context whose connector calls report into f.
func WithFeedback(ctx context.Context) (context.Context, *Feedback) {
	f := &Feedback{}
	return context.WithValue(ctx, feedbackKey{}, f), f
}

// FeedbackFrom returns the context's Feedback, or nil.
func FeedbackFrom(ctx context.Context) *Feedback {
	f, _ := ctx.Value(feedbackKey{}).(*Feedback)
	return f
}

// ReportNearLimit records that the remote system said little quota remains.
func ReportNearLimit(ctx context.Context) {
	if f := FeedbackFrom(ctx); f != nil {
		f.nearLimit.Store(true)
	}
}

// NearLimit reports whether a request reported that little quota remains.
func (f *Feedback) NearLimit() bool { return f != nil && f.nearLimit.Load() }
