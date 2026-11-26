package integrations

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
)

func TestTemplatesAreValidWorkflows(t *testing.T) {
	Register()
	ids := map[string]string{
		"jira": "4af75a2c-00c3-4f2c-a627-2514fcb6cfa1", "confluence": "5bf75a2c-00c3-4f2c-a627-2514fcb6cfa2", "gmail": "6cf75a2c-00c3-4f2c-a627-2514fcb6cfa3",
	}
	seen := map[string]bool{}
	for _, tpl := range Templates() {
		if seen[tpl.ID] {
			t.Fatalf("duplicate template %s", tpl.ID)
		}
		seen[tpl.ID] = true
		if tpl.Start != "jira" && tpl.Start != "schedule" && tpl.Start != "manual" {
			t.Fatalf("%s: unknown start %q", tpl.ID, tpl.Start)
		}
		// Text with quotes and backslashes must stay a valid CEL string.
		document := tpl.Instantiate(ids, func(string) string { return `it's a \ test` })
		if strings.Contains(string(document), "@@") || strings.Contains(string(document), `"$`) {
			t.Fatalf("%s: placeholders left: %s", tpl.ID, document)
		}
		if err := workflow.Validate(document); err != nil {
			t.Fatalf("%s: %v", tpl.ID, err)
		}
		for _, app := range tpl.Apps {
			if !strings.Contains(string(tpl.Definition), `"$`+app+`"`) {
				t.Fatalf("%s: lists %s but does not use it", tpl.ID, app)
			}
		}
		var layout struct{ Nodes map[string]any }
		if json.Unmarshal(tpl.Layout, &layout) != nil || len(layout.Nodes) == 0 {
			t.Fatalf("%s: missing layout", tpl.ID)
		}
	}
}
