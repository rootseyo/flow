package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type stubAction struct {
	output any
	err    error
}

func (s stubAction) Perform(context.Context, ActionCall) (any, error) { return s.output, s.err }
func (s stubAction) Reconcile(context.Context, ActionCall) (any, bool, error) {
	return s.output, s.err == nil, s.err
}

// A job that waited many times is not failed by a first temporary error, while
// repeated errors still end the step.
func TestWaitingDoesNotUseUpAttempts(t *testing.T) {
	run := func(tries int, err error) actionOutcome {
		return perform(context.Background(), &pendingAction{node: compiledNode{action: stubAction{err: err}}, tries: tries,
			call: ActionCall{Attempt: 500, Params: map[string]any{}}})
	}
	if o := run(1, ActionPending{Delay: time.Second}); !o.waiting || o.retry == nil {
		t.Fatalf("waiting: %+v", o)
	}
	if o := run(1, errors.New("connection reset")); o.state == failed || o.retry == nil || o.waiting {
		t.Fatalf("a first error after many waits must be retried: %+v", o)
	}
	if o := run(MaxActionAttempts, errors.New("connection reset")); o.state != failed || o.errorCode != "action_outcome_uncertain" {
		t.Fatalf("repeated errors must end the step: %+v", o)
	}
}

func TestActionBranch(t *testing.T) {
	node := compiledNode{branches: []string{"approved", "rejected"}}
	if o := completed(node, BranchResult{Branch: "rejected", Output: 1}); o.branch != "rejected" || o.state != succeeded || o.output != 1 {
		t.Fatalf("%+v", o)
	}
	if o := completed(node, BranchResult{Branch: "other"}); o.state != failed || o.branch != "" {
		t.Fatalf("an undeclared branch must fail: %+v", o)
	}
	if o := completed(node, "plain"); o.branch != "" || o.state != succeeded {
		t.Fatalf("%+v", o)
	}
}

func TestRequireBranch(t *testing.T) {
	r := newRegistry([]Extension{{Type: "test.decide", Schema: json.RawMessage(`{"type":"object"}`), Action: stubAction{},
		Branches: []string{"approved", "rejected"}, RequireBranch: true}})
	typ, _, err := r.build(Node{ID: "a", Type: "test.decide", Config: map[string]any{}})
	if err != nil || !typ.requireBranch {
		t.Fatalf("%+v %v", typ, err)
	}
	// A condition may still have an edge without a branch.
	typ, _, err = r.build(Node{ID: "c", Type: "core.condition", Config: map[string]any{"expression": "true"}})
	if err != nil || typ.requireBranch || !strings.Contains(strings.Join(typ.Branches, " "), "true") {
		t.Fatalf("%+v %v", typ, err)
	}
}
