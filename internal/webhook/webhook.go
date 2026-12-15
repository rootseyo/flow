// Package webhook starts workflows from inbound HTTP requests (ADR 0026). An
// active core.webhook trigger owns a secret URL token; each accepted request
// becomes a normalized event and starts the workflow in the same transaction,
// like a schedule tick (ADR 0013).
package webhook

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

const (
	TriggerType = "core.webhook"
	EventType   = "webhook.received"
	// PathPrefix is where requests are received; the token follows it.
	PathPrefix = "/api/hooks/"
)

// Schema configures the webhook trigger. The URL is created on activation,
// so the node itself has no settings.
var Schema = json.RawMessage(`{"type": "object", "additionalProperties": false, "properties": {}}`)

var (
	// ErrNotFound covers unknown tokens, inactive workflows and suspended workspaces alike.
	ErrNotFound = errors.New("webhook_not_found")
	// ErrTooLarge means the request does not fit the execution input limits.
	ErrTooLarge = errors.New("webhook_payload_too_large")
)

// NewToken returns a URL token and the hash stored for it.
func NewToken() (token string, hash []byte, hint string) {
	b := make([]byte, 32)
	rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, Hash(token), token[len(token)-4:]
}

// Hash is the stored form of a token.
func Hash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// Request is one inbound call, already size-checked and decoded.
type Request struct {
	Body    json.RawMessage
	Headers map[string]string
	Query   map[string]string
	// IdempotencyKey, when set, makes repeated deliveries start one run.
	IdempotencyKey string
}

type Result struct {
	EventID     string `json:"eventId,omitempty"`
	ExecutionID string `json:"executionId,omitempty"`
	// Duplicate is true when the idempotency key was seen before.
	Duplicate bool `json:"duplicate,omitempty"`
}

type Service struct {
	pool   *pgxpool.Pool
	client *river.Client[pgx.Tx]
	limits quota.Limits
}

func New(pool *pgxpool.Pool, client *river.Client[pgx.Tx], limits quota.Limits) *Service {
	return &Service{pool: pool, client: client, limits: limits}
}

// Receive records the request as an event and starts the workflow. When the
// workspace's monthly executions are used up the event is kept as a
// suppressed delivery and a quota.Exceeded error is returned.
func (s *Service) Receive(ctx context.Context, token string, req Request) (Result, error) {
	var result Result
	var exceeded error
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		sub, err := q.FindWebhookByToken(ctx, Hash(token))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		payload, err := json.Marshal(map[string]any{"body": req.Body, "headers": req.Headers, "query": req.Query})
		if err != nil {
			return err
		}
		now := time.Now()
		key := req.IdempotencyKey
		if key == "" {
			key = credential.NewID()
		}
		event := connector.Event{
			SchemaVersion: connector.EventSchemaVersion, WorkspaceID: sub.WorkspaceID, Connector: "webhook", Source: "webhook",
			Type: EventType, ResourceID: sub.WorkflowID, ResourceKey: sub.NodeID, OccurredAt: now,
			DeduplicationKey: fmt.Sprintf("webhook:%s:%s", sub.WorkflowID, key), Payload: payload, Changes: []connector.Change{},
		}
		row, err := q.InsertEvent(ctx, dbsql.InsertEventParams{
			WorkspaceID: sub.WorkspaceID, Connector: event.Connector, Source: event.Source, Type: event.Type,
			ResourceID: event.ResourceID, ResourceKey: event.ResourceKey, OccurredAt: ts(now),
			DeduplicationKey: event.DeduplicationKey, Payload: payload, Changes: []byte("[]"), Origin: "external",
		})
		if errors.Is(err, pgx.ErrNoRows) {
			result.Duplicate = true
			return nil
		}
		if err != nil {
			return err
		}
		event.ID, event.ReceivedAt, event.CorrelationID = row.ID, row.ReceivedAt.Time, row.CorrelationID
		result.EventID = event.ID
		input, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if workflow.ValidateInput(input) != nil {
			return ErrTooLarge
		}
		executionID, err := workflow.EnqueueEventTx(ctx, tx, s.client, workflow.EventExecution{
			Workspace: sub.WorkspaceID, WorkflowID: sub.WorkflowID, Version: sub.Version,
			RequestedBy: sub.ActivatedBy, EventID: event.ID, Input: input, Limits: s.limits,
		})
		if errors.As(err, new(quota.Exceeded)) {
			// Keep the event as a suppressed delivery, like schedules and polling.
			slog.Warn("Monthly execution limit reached; webhook not started", "workspace", sub.WorkspaceID, "workflow", sub.WorkflowID)
			exceeded = err
			_, err = q.InsertEventDelivery(ctx, dbsql.InsertEventDeliveryParams{EventID: event.ID, WorkflowID: sub.WorkflowID, Suppressed: "execution_limit"})
			return err
		}
		if err != nil {
			return err
		}
		var execution pgtype.UUID
		if err := execution.Scan(executionID); err != nil {
			return err
		}
		if _, err := q.InsertEventDelivery(ctx, dbsql.InsertEventDeliveryParams{EventID: event.ID, WorkflowID: sub.WorkflowID, ExecutionID: execution}); err != nil {
			return err
		}
		result.ExecutionID = executionID
		return q.TouchWebhook(ctx, sub.WorkflowID)
	})
	if err == nil && exceeded != nil {
		return Result{EventID: result.EventID}, exceeded
	}
	return result, err
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
