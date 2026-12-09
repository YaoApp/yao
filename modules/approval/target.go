package approval

import (
	"context"
	"errors"

	"github.com/yaoapp/yao/modules/grant"
)

// ErrUnsupportedTarget is returned when no adapter is registered for a target.
var ErrUnsupportedTarget = errors.New("approval target type is not supported")

// Target is the target-specific projection used by the approval state machine.
type Target interface {
	Type() string
	ID() string
	Name() string
	TeamID() string
	OwnerID() string
}

// FinalizeResult carries adapter-owned rollback state for one finalize call.
type FinalizeResult struct {
	Changes []grant.Change
	State   map[string]any
}

// TargetAdapter owns the resource-type-specific approval behavior.
type TargetAdapter interface {
	Type() string
	Get(ctx context.Context, id string) (Target, error)
	Name(ctx context.Context, target Target) (string, error)
	AuthorizeCreate(ctx context.Context, actor Actor, target Target) error
	AutoApprove(ctx context.Context, actor Actor, target Target) (bool, error)
	ValidateSharePayload(ctx context.Context, actor Actor, target Target, raw map[string]any) (map[string]any, error)
	FinalizeShare(ctx context.Context, task *ApprovalRequest, target Target, grants GrantWriter) (*FinalizeResult, error)
	RollbackShare(ctx context.Context, task *ApprovalRequest, target Target, result *FinalizeResult) error
}
