package workspace

import (
	"context"

	taiws "github.com/yaoapp/tai-golang/types"
)

// Runtime is the narrow Tai workspace capability used by the Workspace module.
type Runtime interface {
	List(ctx context.Context, nodeID string, opts taiws.ListOptions) ([]taiws.RegistryEntry, error)
	Create(ctx context.Context, nodeID string, meta taiws.Meta) (taiws.Workspace, error)
	Open(ctx context.Context, nodeID, workspaceID, branch string) (taiws.Workspace, error)
	Delete(ctx context.Context, nodeID, workspaceID string) error
}
