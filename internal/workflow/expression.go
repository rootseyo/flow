package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

const (
	maxExpressionCost = 10_000
	maxNodeCost       = 50_000
	nodeEvalTimeout   = 100 * time.Millisecond
)

var (
	errBudget = errors.New("expression_budget_exceeded")
	errLoop   = errors.New("loop_limit_exceeded")
)

type evaluateNode func(context.Context, map[string]any) (any, string, error)

func buildTrigger(map[string]any) (evaluateNode, error) {
	return func(_ context.Context, vars map[string]any) (any, string, error) {
		return vars["input"], "", nil
	}, nil
}

var errStopped = errors.New("workflow_stopped")

func buildFail(map[string]any) (evaluateNode, error) {
	return func(context.Context, map[string]any) (any, string, error) {
		return nil, "", errStopped
	}, nil
}

func buildExpression(env *cel.Env, resultType *cel.Type) func(map[string]any) (evaluateNode, error) {
	return func(config map[string]any) (evaluateNode, error) {
		program, err := compileExpression(env, config["expression"].(string), resultType)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, vars map[string]any) (any, string, error) {
			eval := evaluation{}
			value, err := eval.run(ctx, program, vars)
			if err != nil {
				return nil, "", err
			}
			if resultType == cel.BoolType {
				b, ok := value.(types.Bool)
				if !ok {
					return nil, "", errExpression
				}
				return bool(b), fmt.Sprint(bool(b)), nil
			}
			result, err := newOutputBudget().convert(value, 0)
			return result, "", err
		}, nil
	}
}

// buildAction compiles the expression fields of an action node. Evaluation
// yields the action parameters: static fields as configured, expressions as results.
func buildAction(env *cel.Env, expressions []string, templateFields ...string) func(map[string]any) (evaluateNode, error) {
	return func(config map[string]any) (evaluateNode, error) {
		programs := map[string]cel.Program{}
		templates := map[string]template{}
		static := map[string]any{}
		for key, value := range config {
			if slices.Contains(templateFields, key) {
				source, ok := value.(string)
				if !ok {
					return nil, fmt.Errorf("%s must be text", key)
				}
				compiled, err := compileTemplate(env, source)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", key, err)
				}
				templates[key] = compiled
				continue
			}
			if !slices.Contains(expressions, key) {
				static[key] = value
				continue
			}
			source, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("%s must be an expression", key)
			}
			program, err := compileExpression(env, source, nil)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			programs[key] = program
		}
		return func(ctx context.Context, vars map[string]any) (any, string, error) {
			eval := evaluation{}
			params := make(map[string]any, len(config))
			for key, value := range static {
				params[key] = normalizeStatic(value)
			}
			budget := newOutputBudget()
			for key, program := range programs {
				value, err := eval.run(ctx, program, vars)
				if err != nil {
					return nil, "", err
				}
				if params[key], err = budget.convert(value, 1); err != nil {
					return nil, "", err
				}
			}
			for key, t := range templates {
				text, err := t.render(ctx, &eval, vars)
				if err != nil {
					return nil, "", err
				}
				if params[key], err = budget.convert(types.String(text), 1); err != nil {
					return nil, "", err
				}
			}
			return params, "", nil
		}, nil
	}
}

// normalizeStatic converts schema-decoded numbers to JSON-friendly values.
func normalizeStatic(value any) any {
	if number, ok := value.(json.Number); ok {
		if n, err := number.Int64(); err == nil {
			return n
		}
		f, _ := number.Float64()
		return f
	}
	return value
}

func buildForEach(base, loop *cel.Env) func(map[string]any) (evaluateNode, error) {
	return func(config map[string]any) (evaluateNode, error) {
		items, err := compileExpression(base, config["items"].(string), cel.ListType(cel.DynType))
		if err != nil {
			return nil, fmt.Errorf("items: %w", err)
		}
		expression, err := compileExpression(loop, config["expression"].(string), nil)
		if err != nil {
			return nil, fmt.Errorf("expression: %w", err)
		}
		maximum, _ := config["maxItems"].(json.Number).Float64() // Validated schema integer in the range 1–50.
		return func(ctx context.Context, vars map[string]any) (any, string, error) {
			eval := evaluation{}
			value, err := eval.run(ctx, items, vars)
			if err != nil {
				return nil, "", err
			}
			list, ok := value.(traits.Lister)
			if !ok {
				return nil, "", errExpression
			}
			size, ok := list.Size().(types.Int)
			if !ok {
				return nil, "", errExpression
			}
			if size > types.Int(maximum) {
				return nil, "", errLoop
			}
			budget := newOutputBudget()
			budget.values-- // The result array itself.
			results := make([]any, 0, int(size))
			for i := range int64(size) {
				item := list.Get(types.Int(i))
				if types.IsUnknownOrError(item) {
					return nil, "", errExpression
				}
				vars["item"], vars["index"] = item, i
				value, err := eval.run(ctx, expression, vars)
				if err != nil {
					return nil, "", err
				}
				result, err := budget.convert(value, 1)
				if err != nil {
					return nil, "", err
				}
				results = append(results, result)
			}
			return results, "", nil
		}, nil
	}
}

func compileExpression(env *cel.Env, source string, resultType *cel.Type) (cel.Program, error) {
	ast, issues := env.Compile(source)
	if issues.Err() != nil {
		return nil, issues.Err()
	}
	if resultType != nil && ast.OutputType() != cel.DynType && !resultType.IsAssignableType(ast.OutputType()) {
		return nil, fmt.Errorf("expression must return %s", resultType)
	}
	return env.Program(ast, cel.CostLimit(maxExpressionCost), cel.InterruptCheckFrequency(16))
}

type evaluation struct{ cost uint64 }

func (e *evaluation) run(ctx context.Context, program cel.Program, vars map[string]any) (ref.Val, error) {
	if ctx.Err() != nil {
		return nil, errBudget
	}
	value, details, err := program.ContextEval(ctx, vars)
	if details != nil && details.ActualCost() != nil {
		cost := *details.ActualCost()
		e.cost += cost
		if cost > maxExpressionCost || e.cost > maxNodeCost {
			return nil, errBudget
		}
	}
	if ctx.Err() != nil {
		return nil, errBudget
	}
	if err != nil || types.IsUnknownOrError(value) {
		return nil, errExpression
	}
	return value, nil
}
