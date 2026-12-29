package privacy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// sources are the places that receive personal data from Atlassian. Other
// copies, such as the results of later steps, come from these and are found
// when the account is erased. Runs started with the editor's example event
// hold placeholders, not real accounts.
var sources = []string{
	`SELECT received_at, payload::text, changes::text FROM normalized_events
	 WHERE connector = 'jira' AND (payload::text ~ '"accountId"|"mention"' OR changes::text ~ '"accountId"')`,
	`SELECT retrieved_at, fields::text, NULL FROM resource_snapshots WHERE fields::text LIKE '%"accountId"%'`,
	`SELECT created_at, input::text, NULL FROM workflow_executions
	 WHERE input::text ~ '"accountId"|"mention"' AND input->>'connector' = 'jira'
	   AND coalesce(input->>'id', '') <> '00000000-0000-4000-8000-000000000001'`,
	`SELECT coalesce(started_at, finished_at), output::text, NULL FROM workflow_node_executions
	 WHERE output::text LIKE '%"assigneeAccountId"%'`,
}

// collect returns every stored Atlassian account with the time its oldest
// piece of personal data was read.
func collect(ctx context.Context, pool *pgxpool.Pool) (map[string]time.Time, error) {
	oldest := map[string]time.Time{}
	for _, source := range sources {
		rows, err := pool.Query(ctx, source)
		if err != nil {
			return nil, err
		}
		var at time.Time
		var first string
		var second *string
		_, err = pgx.ForEachRow(rows, []any{&at, &first, &second}, func() error {
			found := func(id string) {
				if known, ok := oldest[id]; !ok || at.Before(known) {
					oldest[id] = at
				}
			}
			if second != nil {
				if err := Accounts([]byte(*second), found); err != nil {
					return err
				}
			}
			return Accounts([]byte(first), found)
		})
		if err != nil {
			return nil, err
		}
	}
	return oldest, nil
}

// cutoffs maps an account to the time up to which its data must go. Data read
// later is current and stays.
type cutoffs map[string]time.Time

func (c cutoffs) arguments() (needles []string, before []time.Time) {
	for id, at := range c {
		needles = append(needles, needle(id))
		before = append(before, at)
	}
	return needles, before
}

func (c cutoffs) at(read time.Time) *eraser {
	var ids []string
	for id, before := range c {
		if !read.After(before) {
			ids = append(ids, id)
		}
	}
	return newEraser(ids)
}

var errNotErased = errors.New("personal data is still present after erasure")

const eraseBatch = 50

// erase removes the accounts from everything stored. It works in short
// transactions, so an interrupted erasure continues with what is left.
func erase(ctx context.Context, pool *pgxpool.Pool, accounts cutoffs) error {
	if len(accounts) == 0 {
		return nil
	}
	for _, step := range []func(context.Context, pgx.Tx, cutoffs) (int, error){eraseEvents, eraseSnapshots, eraseRuns} {
		for {
			var done int
			err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) (err error) {
				done, err = step(ctx, tx, accounts)
				return err
			})
			if err != nil {
				return err
			}
			if done < eraseBatch {
				break
			}
		}
	}
	return nil
}

// clean erases one JSON document; the caller has already learned the names.
func (e *eraser) clean(data []byte) ([]byte, error) {
	value, err := decode(data)
	if err != nil {
		return nil, err
	}
	out, err := encode(e.value(value))
	if err == nil && e.mentions(out) {
		err = errNotErased
	}
	return out, err
}

func (e *eraser) learnFrom(documents ...[]byte) error {
	for _, data := range documents {
		if data == nil {
			continue
		}
		value, err := decode(data)
		if err != nil {
			return err
		}
		e.learn(value)
	}
	return nil
}

func eraseEvents(ctx context.Context, tx pgx.Tx, accounts cutoffs) (int, error) {
	needles, before := accounts.arguments()
	type event struct {
		ID               string
		At               time.Time
		Payload, Changes []byte
	}
	rows, err := tx.Query(ctx, `SELECT id::text, received_at, payload::text::bytea, changes::text::bytea FROM (
		SELECT * FROM normalized_events e WHERE EXISTS (
			SELECT 1 FROM unnest($1::text[], $2::timestamptz[]) AS a(needle, before)
			WHERE e.received_at <= a.before AND (position(a.needle IN e.payload::text) > 0 OR position(a.needle IN e.changes::text) > 0))
		LIMIT $3 FOR UPDATE) found`, needles, before, eraseBatch)
	if err != nil {
		return 0, err
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[event])
	if err != nil {
		return 0, err
	}
	for _, item := range events {
		e := accounts.at(item.At)
		if err := e.learnFrom(item.Payload, item.Changes); err != nil {
			return 0, err
		}
		payload, err := e.clean(item.Payload)
		if err != nil {
			return 0, err
		}
		changes, err := e.clean(item.Changes)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE normalized_events SET payload = $2::text::json, changes = $3::text::json WHERE id = $1::uuid`, item.ID, string(payload), string(changes)); err != nil {
			return 0, err
		}
	}
	return len(events), nil
}

// eraseSnapshots drops the whole field value. The poller treats a field
// without a previous value as unknown, so the erasure does not look like a
// change of the issue and starts no workflow.
func eraseSnapshots(ctx context.Context, tx pgx.Tx, accounts cutoffs) (int, error) {
	needles, before := accounts.arguments()
	type snapshot struct {
		Stream, Resource string
		At               time.Time
		Fields           []byte
	}
	rows, err := tx.Query(ctx, `SELECT stream_id::text, resource_id, retrieved_at, fields::text::bytea FROM (
		SELECT * FROM resource_snapshots s WHERE EXISTS (
			SELECT 1 FROM unnest($1::text[], $2::timestamptz[]) AS a(needle, before)
			WHERE s.retrieved_at <= a.before AND position(a.needle IN s.fields::text) > 0)
		LIMIT $3 FOR UPDATE) found`, needles, before, eraseBatch)
	if err != nil {
		return 0, err
	}
	snapshots, err := pgx.CollectRows(rows, pgx.RowToStructByPos[snapshot])
	if err != nil {
		return 0, err
	}
	for _, item := range snapshots {
		e := accounts.at(item.At)
		fields := map[string]json.RawMessage{}
		if err := json.Unmarshal(item.Fields, &fields); err != nil {
			return 0, err
		}
		for name, value := range fields {
			if e.mentions(value) || e.holds(name) {
				delete(fields, name)
			}
		}
		data, err := json.Marshal(fields)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE resource_snapshots SET fields = $3::text::jsonb WHERE stream_id = $1::uuid AND resource_id = $2`, item.Stream, item.Resource, string(data)); err != nil {
			return 0, err
		}
	}
	return len(snapshots), nil
}

// eraseRuns erases everything recorded for a finished run together: input,
// step results, action requests and answers, approval texts and AI prompts. A
// run that has not finished still needs its values; it is erased by a later pass.
func eraseRuns(ctx context.Context, tx pgx.Tx, accounts cutoffs) (int, error) {
	needles, before := accounts.arguments()
	type run struct {
		ID    string
		At    time.Time
		Input []byte
	}
	rows, err := tx.Query(ctx, `SELECT id::text, created_at, input::text::bytea FROM workflow_executions x
		WHERE status IN ('succeeded', 'failed') AND EXISTS (
			SELECT 1 FROM unnest($1::text[], $2::timestamptz[]) AS a(needle, before)
			WHERE x.created_at <= a.before AND (position(a.needle IN x.input::text) > 0
				OR EXISTS (SELECT 1 FROM workflow_node_executions n WHERE n.execution_id = x.id AND position(a.needle IN n.output::text) > 0)
				OR EXISTS (SELECT 1 FROM workflow_action_attempts t WHERE t.execution_id = x.id
					AND (position(a.needle IN t.request::text) > 0 OR position(a.needle IN t.response::text) > 0))))
		LIMIT $3 FOR UPDATE`, needles, before, eraseBatch)
	if err != nil {
		return 0, err
	}
	runs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[run])
	if err != nil {
		return 0, err
	}
	for _, item := range runs {
		if err := eraseRun(ctx, tx, accounts.at(item.At), item.ID, item.Input); err != nil {
			return 0, err
		}
	}
	return len(runs), nil
}

func eraseRun(ctx context.Context, tx pgx.Tx, e *eraser, id string, input []byte) error {
	type step struct {
		Position      int
		First, Second []byte
	}
	read := func(sql string) ([]step, error) {
		rows, err := tx.Query(ctx, sql, id)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[step])
	}
	outputs, err := read(`SELECT position, output::text::bytea, NULL::bytea FROM workflow_node_executions WHERE execution_id = $1::uuid`)
	if err != nil {
		return err
	}
	attempts, err := read(`SELECT position, request::text::bytea, response::text::bytea FROM workflow_action_attempts WHERE execution_id = $1::uuid`)
	if err != nil {
		return err
	}
	if err := e.learnFrom(input); err != nil {
		return err
	}
	for _, s := range slices.Concat(outputs, attempts) {
		if err := e.learnFrom(s.First, s.Second); err != nil {
			return err
		}
	}
	// A missing document stays NULL.
	clean := func(data []byte) (*string, error) {
		if data == nil {
			return nil, nil
		}
		out, err := e.clean(data)
		value := string(out)
		return &value, err
	}
	value, err := clean(input)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE workflow_executions SET input = $2::text::json WHERE id = $1::uuid`, id, value); err != nil {
		return err
	}
	for _, s := range outputs {
		if value, err = clean(s.First); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workflow_node_executions SET output = $3::text::json WHERE execution_id = $1::uuid AND position = $2`, id, s.Position, value); err != nil {
			return err
		}
	}
	for _, s := range attempts {
		request, err := clean(s.First)
		if err != nil {
			return err
		}
		response, err := clean(s.Second)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workflow_action_attempts SET request = $3::text::json, response = $4::text::json WHERE execution_id = $1::uuid AND position = $2`, id, s.Position, request, response); err != nil {
			return err
		}
	}
	// Texts rendered from the values above.
	for _, table := range []struct{ read, write string }{
		{`SELECT id::text, title, message FROM workflow_approvals WHERE execution_id = $1::uuid`,
			`UPDATE workflow_approvals SET title = $2, message = $3 WHERE id = $1::uuid`},
		{`SELECT id::text, prompt, response FROM ai_agent_calls WHERE execution_id = $1::uuid`,
			`UPDATE ai_agent_calls SET prompt = $2, response = $3 WHERE id = $1::text::bigint`},
	} {
		type record struct{ ID, First, Second string }
		rows, err := tx.Query(ctx, table.read, id)
		if err != nil {
			return err
		}
		records, err := pgx.CollectRows(rows, pgx.RowToStructByPos[record])
		if err != nil {
			return err
		}
		for _, r := range records {
			first, second := e.text(r.First), e.text(r.Second)
			if first == r.First && second == r.Second {
				continue
			}
			if _, err := tx.Exec(ctx, table.write, r.ID, first, second); err != nil {
				return err
			}
		}
	}
	return nil
}
