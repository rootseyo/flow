package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/protocol"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5"
)

var (
	ErrInvalid  = errors.New("agent_invalid_registration")
	ErrConflict = errors.New("agent_registration_conflict")
	ErrDisabled = errors.New("agent_enrollment_disabled")
	ErrNotFound = errors.New("agent_not_found")
)

type Status struct {
	Name         string     `json:"name"`
	Tasks        []string   `json:"tasks"`
	Online       bool       `json:"online"`
	LastSeen     *time.Time `json:"lastSeen"`
	Platform     string     `json:"platform"`
	Architecture string     `json:"architecture"`
}

func (m *Master) List(ctx context.Context, workspace string) ([]Status, error) {
	var identities = make(map[string]identity)
	q := dbsql.New(m.pool)
	if m.managed {
		rows, err := q.ListRegisteredAgents(ctx, workspace)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			identities[row.Name] = identity{Tasks: row.Tasks, digest: row.Digest}
		}
	} else {
		for name, entry := range m.agents {
			if entry.Workspace == workspace {
				identities[name] = entry
			}
		}
	}
	items := make([]Status, 0, len(identities))
	if len(identities) == 0 {
		return items, nil
	}
	presence, err := q.ListAgentPresence(ctx, workspace)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]dbsql.ListAgentPresenceRow, len(presence))
	for _, row := range presence {
		byName[row.Name] = row
	}
	for name, entry := range identities {
		item := Status{Name: name, Tasks: entry.Tasks}
		if row, ok := byName[name]; ok && bytes.Equal(row.Digest, entry.digest) {
			item.Online, item.Platform, item.Architecture = row.Online, row.Platform, row.Architecture
			item.LastSeen = &row.LastSeen.Time
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b Status) int { return strings.Compare(a.Name, b.Name) })
	return items, nil
}

func (m *Master) Register(ctx context.Context, workspace, name, hash string, tasks []string) error {
	if !m.managed {
		return ErrDisabled
	}
	digest, err := hex.DecodeString(hash)
	if err != nil || len(digest) != 32 || !protocol.ValidName(name) || len(tasks) == 0 || len(tasks) > 32 {
		return ErrInvalid
	}
	seen := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		if !protocol.ValidName(task) || seen[task] {
			return ErrInvalid
		}
		seen[task] = true
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.LockAgent(ctx, workspace); err != nil {
			return err
		}
		count, err := q.RegisterAgent(ctx, dbsql.RegisterAgentParams{
			WorkspaceID: workspace, Name: name, Digest: digest, Tasks: tasks,
		})
		if err == nil && count != 1 {
			return ErrConflict
		}
		return err
	})
}

func (m *Master) Revoke(ctx context.Context, workspace, name string) error {
	if !m.managed {
		return ErrDisabled
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		if err := q.LockAgent(ctx, workspace); err != nil {
			return err
		}
		count, err := q.RevokeAgent(ctx, dbsql.RevokeAgentParams{WorkspaceID: workspace, Name: name})
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrNotFound
		}
		return q.DeleteAgentPresence(ctx, dbsql.DeleteAgentPresenceParams{WorkspaceID: workspace, Name: name})
	})
}
