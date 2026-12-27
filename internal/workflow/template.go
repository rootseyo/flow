package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"cel.dev/cel-go/cel"
)

// Template text fields: literal text with {{ expression }} placeholders.
const (
	maxTemplateLength       = 64 << 10
	maxTemplatePlaceholders = 64
)

type templatePart struct {
	text    string
	program cel.Program
}

type template []templatePart

func compileTemplate(env *cel.Env, source string) (template, error) {
	if len(source) > maxTemplateLength {
		return nil, errors.New("text is too long")
	}
	var parts template
	rest := source
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			parts = append(parts, templatePart{text: rest})
			return parts, nil
		}
		end := strings.Index(rest[start+2:], "}}")
		if end < 0 {
			return nil, errors.New("unclosed {{ in text")
		}
		if len(parts) >= 2*maxTemplatePlaceholders {
			return nil, errors.New("too many {{ }} placeholders")
		}
		expression := strings.TrimSpace(rest[start+2 : start+2+end])
		if expression == "" {
			return nil, errors.New("empty {{ }} placeholder")
		}
		program, err := compileExpression(env, expression, nil)
		if err != nil {
			return nil, err
		}
		parts = append(parts, templatePart{text: rest[:start]}, templatePart{program: program})
		rest = rest[start+2+end+2:]
	}
}

func (t template) render(ctx context.Context, eval *evaluation, vars map[string]any) (string, error) {
	var out strings.Builder
	for _, part := range t {
		if part.program == nil {
			out.WriteString(part.text)
			continue
		}
		value, err := eval.run(ctx, part.program, vars)
		if err != nil {
			return "", err
		}
		converted, err := newOutputBudget().convert(value, 1)
		if err != nil {
			return "", err
		}
		switch v := converted.(type) {
		case string:
			out.WriteString(v)
		case nil:
		default:
			data, err := json.Marshal(v)
			if err != nil {
				return "", errOutput
			}
			out.Write(data)
		}
		if out.Len() > maxOutputBytes {
			return "", errOutput
		}
	}
	return out.String(), nil
}
