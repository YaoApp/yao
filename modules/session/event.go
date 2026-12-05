package session

import (
	"context"
	"time"

	"github.com/yaoapp/kun/log"
	"github.com/yaoapp/yao/event"
	eventtypes "github.com/yaoapp/yao/event/types"
)

// EventPublisher publishes Session lifecycle events to the global event bus.
type EventPublisher interface {
	Publish(ctx context.Context, eventType string, payload any)
}

type sessionEventHandler struct{}

func init() { event.Register("session", &sessionEventHandler{}) }

func (h *sessionEventHandler) Handle(context.Context, *eventtypes.Event, chan<- eventtypes.Result) {}

func (h *sessionEventHandler) Shutdown(context.Context) error { return nil }

type defaultEventPublisher struct{}

func (defaultEventPublisher) Publish(ctx context.Context, eventType string, payload any) {
	if _, err := event.Push(ctx, eventType, payload); err != nil {
		log.Debug("session event %s skipped: %v", eventType, err)
	}
}

func sessionEventPayload(item *Session, status string) map[string]any {
	if item == nil {
		return map[string]any{}
	}
	return map[string]any{
		"sessionId":        item.SessionID,
		"status":           status,
		"title":            item.Title,
		"computer_id":      item.ComputerID,
		"workspace_id":     item.WorkspaceID,
		"__yao_created_by": item.UserID,
		"__yao_team_id":    item.TeamID,
		"at":               time.Now().UTC(),
	}
}
