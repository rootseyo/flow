// Package connector defines the contracts between the BrightFlow core and its
// connectors. It is the candidate public SDK surface: it must not import
// anything under internal/. Connectors are compiled into the binary; there is
// no dynamic plugin loading.
//
// A connector implements Connector and any of the optional capability
// interfaces below. The core discovers capabilities with type assertions and
// cross-checks them against Descriptor.Capabilities.
package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

type Capability string

const (
	CapAuthentication  Capability = "authentication"
	CapConnectionTest  Capability = "connection_test"
	CapMetadata        Capability = "metadata"
	CapPollingTriggers Capability = "polling_triggers"
	CapWebhookTriggers Capability = "webhook_triggers"
	CapSearchActions   Capability = "search_actions"
	CapWriteActions    Capability = "write_actions"
	CapNormalization   Capability = "event_normalization"
)

// Support communicates whether a feature may be offered to customers.
type Support string

const (
	Supported           Support = "supported"
	InternalUseOnly     Support = "internal_use_only"
	PendingVerification Support = "pending_verification"
	Planned             Support = "planned"
)

type AuthMethod struct {
	Type    string  `json:"type"`
	Support Support `json:"support"`
	Note    string  `json:"note,omitempty"`
}

type EventType struct {
	Type string `json:"type"`
	// Sources lists the ingestion paths that can observe the event.
	Sources []string `json:"sources"`
	// Limitations describes what the event cannot capture, for example
	// intermediate changes between polls.
	Limitations string `json:"limitations,omitempty"`
}

type Descriptor struct {
	Type         string       `json:"type"`
	Name         string       `json:"name"`
	AuthMethods  []AuthMethod `json:"authMethods"`
	Capabilities []Capability `json:"capabilities"`
	EventTypes   []EventType  `json:"eventTypes"`
}

type Connector interface {
	Descriptor() Descriptor
}

// AuthProvider authorizes outgoing requests for one connection. Implementations
// cache and refresh credentials; Invalidate discards a credential the remote
// system rejected.
type AuthProvider interface {
	Authorize(ctx context.Context, req *http.Request) error
	Invalidate(ctx context.Context) error
}

// Identity is the account a connection acts as.
type Identity struct {
	AccountID   string `json:"accountId"`
	DisplayName string `json:"displayName"`
	TimeZone    string `json:"timeZone,omitempty"`
}

type ConnectionValidator interface {
	Test(ctx context.Context, auth AuthProvider) (Identity, error)
}

// PollRequest describes one bounded window of a polling stream.
type PollRequest struct {
	Scope       string
	WindowStart time.Time
	WindowEnd   time.Time
	Fields      []string
	PageToken   string
	PageSize    int
	TimeZone    *time.Location
}

// Resource is one item observed by a poll, with the fields used for change detection.
type Resource struct {
	ID        string
	Key       string
	CreatedAt time.Time
	UpdatedAt time.Time
	Fields    map[string]json.RawMessage
	Raw       json.RawMessage
}

type PollPage struct {
	Resources     []Resource
	NextPageToken string
}

type PollingProvider interface {
	PollPage(ctx context.Context, auth AuthProvider, request PollRequest) (PollPage, error)
}

// Change is one field difference between two observations of a resource.
type Change struct {
	FieldID     string          `json:"fieldId"`
	From        json.RawMessage `json:"from"`
	To          json.RawMessage `json:"to"`
	ChangelogID string          `json:"changelogId,omitempty"`
	Author      string          `json:"author,omitempty"`
	At          *time.Time      `json:"at,omitempty"`
}

// Event is the unified envelope every connector produces. Workflow triggers
// receive it unchanged, whatever the ingestion source.
type Event struct {
	SchemaVersion    string          `json:"schemaVersion"`
	ID               string          `json:"id"`
	WorkspaceID      string          `json:"workspaceId"`
	ConnectionID     string          `json:"connectionId"`
	Connector        string          `json:"connector"`
	Source           string          `json:"source"`
	Type             string          `json:"type"`
	ResourceID       string          `json:"resourceId"`
	ResourceKey      string          `json:"resourceKey"`
	OccurredAt       time.Time       `json:"occurredAt"`
	ReceivedAt       time.Time       `json:"receivedAt"`
	DeduplicationKey string          `json:"deduplicationKey"`
	CorrelationID    string          `json:"correlationId"`
	Payload          json.RawMessage `json:"payload"`
	Changes          []Change        `json:"changes"`
}

const EventSchemaVersion = "1.0"

// EventNormalizer turns observations into events with deterministic
// deduplication keys. previous is nil for a resource seen for the first time.
type EventNormalizer interface {
	Normalize(previous, current *Resource, streamStart time.Time) []Event
}

// ErrorClass lets the core react to failures without knowing the connector.
type ErrorClass string

const (
	ErrAuthentication ErrorClass = "AUTHENTICATION_FAILED"
	ErrPermission     ErrorClass = "PERMISSION_DENIED"
	ErrRateLimited    ErrorClass = "RATE_LIMITED"
	ErrUnreachable    ErrorClass = "UNREACHABLE"
	ErrInvalidRequest ErrorClass = "INVALID_REQUEST"
	ErrRemote         ErrorClass = "REMOTE_ERROR"
)

// ClassifiedError is implemented by connector errors.
type ClassifiedError interface {
	error
	Class() ErrorClass
	// RetryAfter is the minimum wait the remote system asked for, or zero.
	RetryAfter() time.Duration
}
