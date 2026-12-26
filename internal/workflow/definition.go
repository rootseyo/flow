package workflow

import (
	"encoding/json"
	"fmt"
	"slices"
)

const MaxDefinitionBytes = 128 << 10

type definition struct {
	Nodes []Node `json:"nodes"`
	Edges []edge `json:"edges"`
}

type Node struct {
	ID     string         `json:"id"`
	Type   string         `json:"type"`
	Config map[string]any `json:"config"`
	// OnError is "stop" (default) or "continue" (ADR 0025).
	OnError string `json:"onError,omitempty"`
}

// errorBranch is the branch a node with onError "continue" takes when it fails.
const errorBranch = "error"

type edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	When string `json:"when"`
}

type compiledNode struct {
	id       string
	evaluate evaluateNode
	action   ActionHandler
	// branches an action may return.
	branches []string
	// continueOnError records a failure as the node's result and lets the
	// execution go on; only the node's "error" edges are followed.
	continueOnError bool
	incoming        []edge
	ancestors       []string
}

type ValidationError string

func (e ValidationError) Error() string { return string(e) }

func Validate(document json.RawMessage) error {
	_, err := compile(document)
	return err
}

func compile(document json.RawMessage) ([]compiledNode, error) {
	plan, err := compileDefinition(document)
	if err != nil {
		return nil, ValidationError(err.Error())
	}
	return plan, nil
}

func compileDefinition(document json.RawMessage) ([]compiledNode, error) {
	if len(document) > MaxDefinitionBytes {
		return nil, fmt.Errorf("workflow definition exceeds %d bytes", MaxDefinitionBytes)
	}
	decoded, err := decodeJSON(document)
	if err != nil {
		return nil, fmt.Errorf("invalid workflow JSON: %w", err)
	}
	r := current()
	if err := r.schema.Validate(decoded); err != nil {
		return nil, err
	}
	// Use the same validated representation, including node configuration values.
	root := decoded.(map[string]any)
	var graph definition
	for _, entry := range root["nodes"].([]any) {
		n := entry.(map[string]any)
		onError, _ := n["onError"].(string)
		graph.Nodes = append(graph.Nodes, Node{
			ID: n["id"].(string), Type: n["type"].(string), Config: n["config"].(map[string]any), OnError: onError,
		})
	}
	for _, entry := range root["edges"].([]any) {
		e := entry.(map[string]any)
		when, _ := e["when"].(string)
		graph.Edges = append(graph.Edges, edge{From: e["from"].(string), To: e["to"].(string), When: when})
	}

	types := make(map[string]nodeType, len(graph.Nodes))
	nodes := make(map[string]compiledNode, len(graph.Nodes))
	trigger := ""
	for _, node := range graph.Nodes {
		if _, exists := nodes[node.ID]; exists {
			return nil, fmt.Errorf("duplicate node ID %q", node.ID)
		}
		typ, evaluator, err := r.build(node)
		if err != nil {
			return nil, fmt.Errorf("node %q: %w", node.ID, err)
		}
		if typ.Trigger {
			if trigger != "" {
				return nil, fmt.Errorf("workflow requires exactly one trigger")
			}
			trigger = node.ID
		}
		continueOnError := node.OnError == "continue"
		if continueOnError && typ.Trigger {
			return nil, fmt.Errorf("node %q: a trigger cannot continue on error", node.ID)
		}
		types[node.ID] = typ
		nodes[node.ID] = compiledNode{id: node.ID, evaluate: evaluator, action: typ.action, branches: typ.Branches, continueOnError: continueOnError}
	}
	if trigger == "" {
		return nil, fmt.Errorf("workflow requires exactly one trigger")
	}

	outgoing := make(map[string][]edge)
	seen := make(map[edge]bool)
	for _, e := range graph.Edges {
		from, fromExists := types[e.From]
		to, toExists := nodes[e.To]
		if !fromExists || !toExists {
			return nil, fmt.Errorf("edge %q -> %q references an unknown node", e.From, e.To)
		}
		if e.To == trigger || e.From == e.To {
			return nil, fmt.Errorf("invalid edge %q -> %q", e.From, e.To)
		}
		if e.When == errorBranch {
			if !nodes[e.From].continueOnError {
				return nil, fmt.Errorf("node %q must continue on error to have an error branch", e.From)
			}
		} else if e.When != "" && !slices.Contains(from.Branches, e.When) {
			return nil, fmt.Errorf("node %q cannot emit branch %q", e.From, e.When)
		} else if e.When == "" && from.requireBranch {
			return nil, fmt.Errorf("edge %q -> %q must name a branch of %q", e.From, e.To, e.From)
		}
		if seen[e] {
			return nil, fmt.Errorf("duplicate edge %q -> %q for branch %q", e.From, e.To, e.When)
		}
		seen[e] = true
		to.incoming = append(to.incoming, e)
		nodes[e.To] = to
		outgoing[e.From] = append(outgoing[e.From], e)
	}
	return orderNodes(graph.Nodes, trigger, nodes, outgoing)
}

func orderNodes(declared []Node, trigger string, nodes map[string]compiledNode, outgoing map[string][]edge) ([]compiledNode, error) {
	remaining := make(map[string]int, len(nodes))
	for _, node := range declared {
		remaining[node.ID] = len(nodes[node.ID].incoming)
		if remaining[node.ID] == 0 && node.ID != trigger {
			return nil, fmt.Errorf("node %q is disconnected from the trigger", node.ID)
		}
	}
	ready := []string{trigger}
	plan := make([]compiledNode, 0, len(nodes))
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		node := nodes[id]
		ancestors := make(map[string]bool)
		for _, e := range node.incoming {
			ancestors[e.From] = true
			for _, source := range nodes[e.From].ancestors {
				ancestors[source] = true
			}
		}
		for _, prior := range plan {
			if ancestors[prior.id] {
				node.ancestors = append(node.ancestors, prior.id)
			}
		}
		nodes[id] = node
		plan = append(plan, node)
		for _, e := range outgoing[id] {
			remaining[e.To]--
			if remaining[e.To] == 0 {
				ready = append(ready, e.To)
			}
		}
	}
	if len(plan) != len(nodes) {
		return nil, fmt.Errorf("workflow contains a cycle")
	}
	return plan, nil
}
