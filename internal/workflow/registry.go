package workflow

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"cel.dev/cel-go/cel"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed workflow-v1.schema.json
var schemaFS embed.FS

const schemaID = "https://brightflow.brightnetworks.kr/schemas/workflow-v1.json"

type NodeType struct {
	Type         string   `json:"type"`
	ConfigSchema string   `json:"configSchema"`
	Branches     []string `json:"branches"`
	Trigger      bool     `json:"trigger"`
}

// Extension adds a node type contributed by a connector. The workflow core
// never imports connector packages; connectors register themselves at startup.
type Extension struct {
	Type string
	// Schema is the JSON Schema of the node configuration.
	Schema   json.RawMessage
	Branches []string
	// RequireBranch refuses edges that leave the node without naming a branch,
	// for steps such as approvals where following every result would be unsafe.
	RequireBranch bool
	Trigger       bool
	// Sample is an example execution input of a trigger, shown in the editor
	// to test a workflow before real events arrive. It may be nil.
	Sample json.RawMessage
	// Validate performs checks the schema cannot express. It may be nil.
	Validate func(config map[string]any) error
	// Action makes the node side-effecting. Expressions lists the configuration
	// fields that hold CEL expressions; they are evaluated once per execution
	// and the results, with the remaining static fields, form the action's parameters.
	Action      ActionHandler
	Expressions []string
	// Templates lists text fields in which each {{ expression }} is replaced
	// by the CEL expression's value (strings as they are, other values as
	// JSON). They suit long text such as prompts.
	Templates []string
	// AdministratorOnly reports whether a node configuration may only be
	// published by a workspace administrator. It may be nil.
	AdministratorOnly func(config map[string]any) bool
	// Protected marks a control such as an approval. While the latest version
	// of a workflow contains one, only administrators may publish the next
	// version, or run or activate an older one. Only administrators may delete
	// a workflow whose runs reached one.
	Protected bool
	// Reservable lets a workspace reserve publishing workflows with this node
	// to administrators, for steps that act inside the customer's network. Only
	// administrators may delete a workflow whose runs reached one.
	Reservable bool
}

var (
	registryOnce sync.Once
	registryMu   sync.Mutex
	extensions   []Extension
	built        registry
)

// Register adds a node type. It must be called before the first workflow is
// validated, typically from main or an init function; later calls panic.
func Register(e Extension) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if built.schema != nil {
		panic("workflow: Register called after the registry was built")
	}
	extensions = append(extensions, e)
}

func current() registry {
	registryOnce.Do(func() {
		registryMu.Lock()
		defer registryMu.Unlock()
		built = newRegistry(extensions)
	})
	return built
}

func definitionName(typ string) string {
	return strings.NewReplacer(".", "_", "-", "_").Replace(typ) + "Config"
}

type nodeType struct {
	NodeType
	config *jsonschema.Schema
	build  func(map[string]any) (evaluateNode, error)
	action ActionHandler
	admin  func(map[string]any) bool
	sample json.RawMessage
	// requireBranch: every outgoing edge must name a branch.
	requireBranch bool
	protected     bool
	reservable    bool
}

type registry struct {
	document []byte
	schema   *jsonschema.Schema
	nodes    []nodeType
}

func newRegistry(extra []Extension) registry {
	document, err := schemaFS.ReadFile("workflow-v1.schema.json")
	if err != nil {
		panic(err)
	}
	if len(extra) > 0 {
		var root map[string]json.RawMessage
		var defs map[string]json.RawMessage
		if json.Unmarshal(document, &root) != nil || json.Unmarshal(root["$defs"], &defs) != nil {
			panic("workflow: invalid embedded schema")
		}
		for _, e := range extra {
			name := definitionName(e.Type)
			if _, exists := defs[name]; exists {
				panic("workflow: duplicate node type " + e.Type)
			}
			defs[name] = e.Schema
		}
		root["$defs"], _ = json.Marshal(defs)
		if document, err = json.MarshalIndent(root, "", "  "); err != nil {
			panic(err)
		}
	}
	schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(document))
	if err != nil {
		panic(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(schemaID, schema); err != nil {
		panic(err)
	}
	base, err := cel.NewEnv(
		cel.Variable("input", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("nodes", cel.MapType(cel.StringType, cel.DynType)),
		cel.ParserExpressionSizeLimit(2048), cel.ParserRecursionLimit(32), cel.ExpressionNodeLimit(256),
	)
	if err != nil {
		panic(err)
	}
	loop, err := base.Extend(cel.Variable("item", cel.DynType), cel.Variable("index", cel.IntType))
	if err != nil {
		panic(err)
	}
	nodes := []nodeType{
		{NodeType: NodeType{"core.trigger", "#/$defs/triggerConfig", []string{}, true}, build: buildTrigger},
		{NodeType: NodeType{"core.condition", "#/$defs/expressionConfig", []string{"true", "false"}, false}, build: buildExpression(base, cel.BoolType)},
		{NodeType: NodeType{"core.transform", "#/$defs/expressionConfig", []string{}, false}, build: buildExpression(base, nil)},
		{NodeType: NodeType{"core.forEach", "#/$defs/forEachConfig", []string{}, false}, build: buildForEach(base, loop)},
		// Marks the run failed on purpose, typically on a condition's false branch.
		{NodeType: NodeType{"core.fail", "#/$defs/failConfig", []string{}, false}, build: buildFail},
	}
	for _, e := range extra {
		if e.Trigger == (e.Action != nil) {
			panic("workflow: an extension must be either a trigger or an action")
		}
		validate, expressions, templates := e.Validate, e.Expressions, e.Templates
		build := buildTrigger
		if e.Action != nil {
			build = buildAction(base, expressions, templates...)
		}
		nodes = append(nodes, nodeType{
			NodeType:      NodeType{e.Type, "#/$defs/" + definitionName(e.Type), append([]string{}, e.Branches...), e.Trigger},
			action:        e.Action,
			admin:         e.AdministratorOnly,
			sample:        e.Sample,
			requireBranch: e.RequireBranch,
			protected:     e.Protected,
			reservable:    e.Reservable,
			build: func(config map[string]any) (evaluateNode, error) {
				if validate != nil {
					if err := validate(config); err != nil {
						return nil, err
					}
				}
				return build(config)
			},
		})
	}
	for i := range nodes {
		nodes[i].config = compiler.MustCompile(schemaID + nodes[i].ConfigSchema)
	}
	return registry{document: document, schema: compiler.MustCompile(schemaID), nodes: nodes}
}

func Schema() json.RawMessage { return bytes.Clone(current().document) }

// SampleInput returns the example execution input of a trigger type.
func SampleInput(typ string) (json.RawMessage, bool) {
	for _, node := range current().nodes {
		if node.Type == typ && node.Trigger && node.sample != nil {
			return bytes.Clone(node.sample), true
		}
	}
	return nil, false
}

func NodeTypes() []NodeType {
	r := current()
	result := make([]NodeType, 0, len(r.nodes))
	for _, node := range r.nodes {
		typ := node.NodeType
		typ.Branches = append([]string{}, typ.Branches...)
		result = append(result, typ)
	}
	return result
}

func (r registry) build(node Node) (nodeType, evaluateNode, error) {
	for _, typ := range r.nodes {
		if node.Type != typ.Type {
			continue
		}
		if err := typ.config.Validate(node.Config); err != nil {
			return nodeType{}, nil, err
		}
		evaluator, err := typ.build(node.Config)
		return typ, evaluator, err
	}
	return nodeType{}, nil, fmt.Errorf("unknown node type %q", node.Type)
}

// requiresAdministrator reports whether a valid definition contains a node
// that only workspace administrators may publish.
func (r registry) requiresAdministrator(document json.RawMessage) bool {
	return r.contains(document, func(typ nodeType, node Node) bool { return typ.admin != nil && typ.admin(node.Config) })
}

// protects reports whether a valid definition contains a protected node.
func (r registry) protects(document json.RawMessage) bool {
	return r.contains(document, func(typ nodeType, _ Node) bool { return typ.protected })
}

// reservable reports whether a valid definition contains a node that a
// workspace may reserve to administrators.
func (r registry) reservable(document json.RawMessage) bool {
	return r.contains(document, func(typ nodeType, _ Node) bool { return typ.reservable })
}

// ordinaryTypes lists the node types that are neither protected nor reservable.
// Types that are no longer registered are missing from it, so their runs count
// as accountable.
func (r registry) ordinaryTypes() []string {
	var types []string
	for _, typ := range r.nodes {
		if !typ.protected && !typ.reservable {
			types = append(types, typ.Type)
		}
	}
	return types
}

// contains errs on the safe side: an unreadable definition matches.
func (r registry) contains(document json.RawMessage, match func(nodeType, Node) bool) bool {
	var graph definition
	if json.Unmarshal(document, &graph) != nil {
		return true
	}
	for _, node := range graph.Nodes {
		for _, typ := range r.nodes {
			if typ.Type == node.Type && match(typ, node) {
				return true
			}
		}
	}
	return false
}
