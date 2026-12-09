package workspaces

import (
	"context"

	workspace "github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
)

// Cascade adapts the Workspace service to the Computer deletion lifecycle.
type Cascade struct {
	Service *workspace.Service
}

// NewCascade creates a Computer workspace cascade adapter.
func NewCascade(service *workspace.Service) *Cascade {
	return &Cascade{Service: service}
}

// CountByComputer returns the number of Workspaces bound to a Computer.
func (c *Cascade) CountByComputer(ctx context.Context, computerID string) (int, error) {
	return c.Service.CountByComputer(ctx, computerID)
}

// DeleteByComputer removes Workspace metadata and best-effort runtime resources.
func (c *Cascade) DeleteByComputer(ctx context.Context, userID, teamID, computerID string, skipRuntime bool) (int, error) {
	result, err := c.Service.DeleteByComputer(ctx, workspace.Principal{UserID: userID, TeamID: teamID}, computerID, wstypes.CascadeOptions{SkipRuntime: skipRuntime})
	return result.Deleted, err
}
