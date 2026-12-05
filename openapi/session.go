package openapi

import (
	"context"
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/modules/computer"
	sessionmodule "github.com/yaoapp/yao/modules/session"
	"github.com/yaoapp/yao/modules/workspace"
	opensessions "github.com/yaoapp/yao/openapi/sessions"
)

// attachSessions wires the Session API to the shared Computer and Workspace
// services. It mirrors attachOAuth: the OpenAPI composition root only supplies
// dependencies; all Session-specific policy stays in this package/module.
func (openapi *OpenAPI) attachSessions(group *gin.RouterGroup, computers *computer.Service, workspaces *workspace.Service) *sessionmodule.Service {
	service := sessionmodule.NewService(sessionmodule.Options{
		Runtime: sessionmodule.NewTaiRuntime(),
		ResolveNode: func(ctx context.Context, p sessionmodule.Principal, computerID string) (string, error) {
			item, err := computers.Get(ctx, computerID)
			if err != nil || item == nil {
				return "", fmt.Errorf("%w: computer not found", sessionmodule.ErrInvalid)
			}
			if !p.IsAdmin && item.UserID != p.UserID && (p.TeamID == "" || item.TeamID != p.TeamID) {
				return "", sessionmodule.ErrForbidden
			}
			if item.NodeID == "" {
				return "", fmt.Errorf("%w: computer has no node", sessionmodule.ErrRuntimeUnavailable)
			}
			return item.NodeID, nil
		},
		ValidateWorkspace: func(ctx context.Context, p sessionmodule.Principal, workspaceID string) error {
			_, err := workspaces.Check(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID, System: p.IsAdmin}, workspaceID, "use")
			return err
		},
		ResolveWorkspace: func(ctx context.Context, p sessionmodule.Principal, workspaceID string) (string, error) {
			item, err := workspaces.Get(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID, System: p.IsAdmin}, workspaceID)
			if err != nil {
				return "", err
			}
			if item.RemoteID == "" {
				return "", fmt.Errorf("%w: workspace is not provisioned", sessionmodule.ErrRuntimeUnavailable)
			}
			return item.RemoteID, nil
		},
		ResolveLLM: resolveSessionLLM,
		EnsureBranch: func(ctx context.Context, p sessionmodule.Principal, workspaceID, branch string) error {
			handle, err := workspaces.Open(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID, System: p.IsAdmin}, workspaceID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessWrite})
			if err != nil {
				return err
			}
			defer handle.Close()
			branches, err := handle.ListBranches(ctx)
			if err != nil {
				return err
			}
			for _, item := range branches {
				if item.Name == branch {
					return nil
				}
			}
			_, err = handle.CreateBranch(ctx, branch, "main", nil)
			return err
		},
	})

	guard := openapi.OAuth.Guard
	opensessions.Attach(group, guard, service)
	opensessions.AttachStreams(group, guard, service, resolveRealtimeProviders)
	opensessions.AttachBranches(group, guard, service, sessionBranches{service: workspaces})
	return service
}
