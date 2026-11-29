package approval

import (
	"context"
	"time"

	"github.com/yaoapp/kun/log"
	"github.com/yaoapp/yao/event"
	eventtypes "github.com/yaoapp/yao/event/types"
)

const approvalEventPrefix = "approval"

type approvalEventHandler struct{}

func init() {
	event.Register(approvalEventPrefix, &approvalEventHandler{})
}

func (h *approvalEventHandler) Handle(context.Context, *eventtypes.Event, chan<- eventtypes.Result) {}

func (h *approvalEventHandler) Shutdown(context.Context) error { return nil }

type defaultEventPublisher struct{}

func (defaultEventPublisher) Publish(ctx context.Context, eventType string, payload any) {
	if _, err := event.Push(ctx, eventType, payload); err != nil {
		log.Debug("approval event %s skipped: %v", eventType, err)
	}
}

func eventPayload(task *ApprovalRequest, reason string) map[string]any {
	if task == nil {
		return map[string]any{}
	}
	var teamID any
	if task.TeamID != "" {
		teamID = task.TeamID
	}
	var decidedBy any
	if task.DecidedBy != "" {
		decidedBy = task.DecidedBy
	}
	var reasonValue any
	if reason != "" {
		reasonValue = reason
	}
	return map[string]any{
		"approval_id":       task.ID,
		"target_type":       task.TargetType,
		"target_id":         task.TargetID,
		"request_type":      task.RequestType,
		"action":            task.Action,
		"status":            task.Status,
		"flow_slug":         task.FlowSlug,
		"flow_version":      task.FlowVersion,
		"requested_by":      task.RequestedBy,
		"team_id":           teamID,
		"current_step":      task.CurrentStep,
		"current_approvers": task.CurrentApprovers,
		"decided_by":        decidedBy,
		"reason":            reasonValue,
		"at":                time.Now().UTC(),
	}
}
