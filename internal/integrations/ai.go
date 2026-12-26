package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/ai"
	"github.com/BrightNetworks-kr/B-Flow/internal/aiagent"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
)

// AIPrompt sends a prompt to a workspace AI agent (ADR 0028).
const AIPrompt = "ai.prompt"

const maxAIOutput = 24 << 10

var aiAgents atomic.Pointer[aiagent.Service]

// ConfigureAI supplies the AI agent service; without it ai.prompt steps fail
// with ai_agents_disabled.
func ConfigureAI(service *aiagent.Service) { aiAgents.Store(service) }

// AIPromptSchema: prompt and system are templates whose {{ }} parts are CEL.
// The properties are written in the order the editor shows them.
var AIPromptSchema = json.RawMessage(fmt.Sprintf(`{"type":"object","additionalProperties":false,"required":["aiAgentId","prompt"],"properties":{`+
	`"aiAgentId":{"type":"string","pattern":"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$","x-options":"aiAgents"},`+
	`"prompt":{"type":"string","minLength":1,"maxLength":%d,"x-format":"template"},`+
	`"system":{"type":"string","maxLength":%d,"x-format":"template"},`+
	`"maxTokens":{"type":"integer","minimum":1,"maximum":%d,"default":%d},`+
	`"timeoutSeconds":{"type":"integer","minimum":5,"maximum":%d,"default":%d},`+
	`"parseJson":{"type":"boolean","default":true}}}`,
	ai.MaxSystem*2, ai.MaxSystem, ai.MaxMaxTokens, ai.DefaultMaxTokens,
	int(ai.DefaultTimeout/time.Second), int(ai.DefaultTimeout/time.Second)))

func registerAIAction() {
	workflow.Register(workflow.Extension{
		Type: AIPrompt, Schema: AIPromptSchema, Action: aiPrompt{}, Templates: []string{"prompt", "system"},
	})
}

// aiPrompt only reads: a retry sends the prompt again (and is billed again).
type aiPrompt struct{}

func (aiPrompt) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	service := aiAgents.Load()
	if service == nil {
		return nil, &workflow.ActionError{Code: "ai_agents_disabled", Permanent: true}
	}
	result, err := service.Run(ctx, call.Workspace, text(call, "aiAgentId"), aiagent.Prompt{
		Prompt: text(call, "prompt"), System: text(call, "system"),
		MaxTokens: number(call.Params["maxTokens"], ai.DefaultMaxTokens),
		Timeout:   time.Duration(number(call.Params["timeoutSeconds"], 0)) * time.Second,
		Source:    "workflow", ExecutionID: call.ExecutionID, NodeID: call.NodeID,
	})
	if err != nil {
		return nil, aiActionError(err)
	}
	// Node outputs are limited to 64 KiB; the full answer stays in the call history.
	answer, truncated := result.Text, false
	if len(answer) > maxAIOutput {
		answer, truncated = strings.ToValidUTF8(answer[:maxAIOutput], ""), true
	}
	out := map[string]any{
		"text": answer, "truncated": truncated, "agent": result.Agent, "provider": result.Provider, "model": result.Model,
		"stopReason": result.StopReason, "callId": result.CallID, "durationMs": result.DurationMs,
		"usage": map[string]any{"inputTokens": result.InputTokens, "outputTokens": result.OutputTokens},
	}
	if flag(call, "parseJson", true) && !truncated && len(answer) <= maxAIOutput/2 {
		if value, ok := parseJSON(result.Text); ok {
			out["json"] = value
			// An answer nested too deeply, for example, stays available as text.
			if !workflow.ValidOutput(out) {
				delete(out, "json")
			}
		}
	}
	return out, nil
}

func (aiPrompt) Reconcile(context.Context, workflow.ActionCall) (any, bool, error) {
	return nil, false, nil
}

func aiActionError(err error) error {
	var e *ai.Error
	switch {
	case errors.Is(err, aiagent.ErrNotFound):
		return &workflow.ActionError{Code: "ai_agent_not_found", Permanent: true}
	case errors.As(err, &e) && e.Retryable:
		return &workflow.ActionError{Code: e.Code, RetryAfter: e.RetryAfter}
	case errors.As(err, &e):
		return &workflow.ActionError{Code: e.Code, Permanent: true}
	}
	return err
}

// parseJSON reads an object or array answer, also inside a ``` fence.
func parseJSON(text string) (any, bool) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") {
		text = strings.TrimPrefix(strings.TrimPrefix(text, "```json"), "```")
		text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "```"))
	}
	if !strings.HasPrefix(text, "{") && !strings.HasPrefix(text, "[") {
		return nil, false
	}
	var value any
	if json.Unmarshal([]byte(text), &value) != nil {
		return nil, false
	}
	return value, true
}
