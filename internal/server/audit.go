package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	defaultAuditLimit = 50
	maxAuditLimit     = 200
)

var (
	auditActionPrefix = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)
	auditUUIDPattern  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func formatUUID(b [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// AuditLogEntry is a single workspace audit log record safe to expose to Administrators.
type AuditLogEntry struct {
	ID         string          `json:"id"`
	Action     string          `json:"action"`
	Actor      string          `json:"actor"`
	ActorName  string          `json:"actorName,omitempty"`
	ActorEmail string          `json:"actorEmail,omitempty"`
	ResourceID string          `json:"resourceId,omitempty"`
	Detail     json.RawMessage `json:"detail,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
}

func encodeAuditCursor(t time.Time, id string) string {
	raw := t.UTC().Format(time.RFC3339Nano) + "|" + id
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeAuditCursor(raw string) (time.Time, string, bool) {
	if raw == "" || len(raw) > 128 {
		return time.Time{}, "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return time.Time{}, "", false
	}
	ts, id, ok := strings.Cut(string(decoded), "|")
	if !ok {
		return time.Time{}, "", false
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, "", false
	}
	if !auditUUIDPattern.MatchString(id) {
		return time.Time{}, "", false
	}
	return t, id, true
}

// escapeLike escapes SQL LIKE wildcards so the prefix matches literally.
func escapeLike(prefix string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(prefix)
}

func (a *api) listAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := defaultAuditLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxAuditLimit {
			problem(w, 400, "invalid_limit")
			return
		}
		limit = n
	}
	prefix := strings.TrimSpace(q.Get("action"))
	if prefix != "" && !auditActionPrefix.MatchString(prefix) {
		problem(w, 400, "invalid_action_filter")
		return
	}
	params := dbsql.ListAuditLogsParams{
		WorkspaceID:  actor(r).WorkspaceID,
		ActionPrefix: escapeLike(prefix),
		PageLimit:    int32(limit + 1),
	}
	if cursor := strings.TrimSpace(q.Get("cursor")); cursor != "" {
		t, id, ok := decodeAuditCursor(cursor)
		if !ok {
			problem(w, 400, "invalid_cursor")
			return
		}
		params.HasCursor = true
		params.CursorTime = pgtype.Timestamptz{Time: t, Valid: true}
		params.CursorID = id
	}
	rows, err := dbsql.New(a.store.DB).ListAuditLogs(r.Context(), params)
	if err != nil {
		internal(w, r, err)
		return
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		next = encodeAuditCursor(last.CreatedAt.Time, last.ID)
	}
	items := make([]AuditLogEntry, 0, len(rows))
	for _, row := range rows {
		entry := AuditLogEntry{
			ID:         row.ID,
			Action:     row.Action,
			Actor:      row.Actor,
			ActorName:  row.ActorName,
			ActorEmail: row.ActorEmail,
			CreatedAt:  row.CreatedAt.Time,
		}
		if row.ResourceID.Valid {
			entry.ResourceID = formatUUID(row.ResourceID.Bytes)
		}
		if len(row.Detail) > 0 && string(row.Detail) != "{}" && json.Valid(row.Detail) {
			entry.Detail = row.Detail
		}
		items = append(items, entry)
	}
	respond(w, 200, map[string]any{"items": items, "next": next})
}
