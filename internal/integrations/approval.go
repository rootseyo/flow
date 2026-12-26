package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/BrightNetworks-kr/B-Flow/internal/approvals"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
)

// Approval waits for a person's decision (ADR 0029).
const Approval = "core.approval"

var approvalService atomic.Pointer[approvals.Service]

// ConfigureApprovals supplies the approval service; without it approval steps
// fail with approvals_disabled.
func ConfigureApprovals(service *approvals.Service) { approvalService.Store(service) }

// ApprovalSchema: title and message are templates whose {{ }} parts are CEL.
// The properties are written in the order the editor shows them.
var ApprovalSchema = json.RawMessage(fmt.Sprintf(`{"type":"object","additionalProperties":false,"required":["title","approvers"],"properties":{`+
	`"title":{"type":"string","minLength":1,"maxLength":500,"x-format":"template"},`+
	`"message":{"type":"string","maxLength":%d,"x-format":"template"},`+
	`"approvers":{"type":"string","enum":["administrators","members"],"default":"administrators"},`+
	`"members":{"type":"array","maxItems":20,"uniqueItems":true,"x-options":"members","x-when":{"approvers":"members"},`+
	`"items":{"type":"string","pattern":"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"}},`+
	`"timeoutHours":{"type":"integer","minimum":1,"maximum":%d,"default":%d},`+
	`"allowRequester":{"type":"boolean","default":false}}}`,
	approvals.MaxMessage, approvals.MaxTimeoutHours, approvals.DefaultTimeoutHours))

func registerApproval() {
	workflow.Register(workflow.Extension{
		Type: Approval, Schema: ApprovalSchema, Action: approvalStep{}, Templates: []string{"title", "message"},
		Branches: []string{approvals.Approved, approvals.Rejected}, RequireBranch: true, Protected: true,
		Validate: func(config map[string]any) error {
			members, _ := config["members"].([]any)
			if config["approvers"] == "members" && len(members) == 0 {
				return errors.New("choose at least one approver")
			}
			return nil
		},
	})
}

type approvalStep struct{}

func (approvalStep) Perform(ctx context.Context, call workflow.ActionCall) (any, error) {
	service := approvalService.Load()
	if service == nil {
		return nil, &workflow.ActionError{Code: "approvals_disabled", Permanent: true}
	}
	request := approvals.Request{
		Workspace: call.Workspace, ExecutionID: call.ExecutionID, NodeID: call.NodeID,
		Title: text(call, "title"), Message: text(call, "message"),
		AllowRequester: flag(call, "allowRequester", false),
		TimeoutHours:   number(call.Params["timeoutHours"], approvals.DefaultTimeoutHours),
	}
	if text(call, "approvers") == "members" {
		members, _ := call.Params["members"].([]any)
		for _, member := range members {
			if id, ok := member.(string); ok {
				request.Approvers = append(request.Approvers, id)
			}
		}
		// An empty list would mean every Administrator.
		if len(request.Approvers) == 0 {
			return nil, &workflow.ActionError{Code: "approval_no_approver", Permanent: true}
		}
	}
	if err := service.Ask(ctx, request); err != nil {
		return nil, err
	}
	result, _, err := service.Outcome(ctx, call.ExecutionID, call.NodeID)
	return result, err
}

func (approvalStep) Reconcile(ctx context.Context, call workflow.ActionCall) (any, bool, error) {
	service := approvalService.Load()
	if service == nil {
		return nil, false, &workflow.ActionError{Code: "approvals_disabled", Permanent: true}
	}
	return service.Outcome(ctx, call.ExecutionID, call.NodeID)
}
