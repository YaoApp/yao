package workspaces

import (
	"context"

	"github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	workspace "github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
	"github.com/yaoapp/yao/openapi/oauth/acl/role"
)

// GrantAuthorizer is the grant read/write subset used by Workspace access.
type GrantAuthorizer interface {
	Authorize(ctx context.Context, req grant.AccessRequest) (grant.Decision, error)
	ListAccessibleIDs(ctx context.Context, subject grant.Subject, resourceType string, permission string, limit int) ([]string, error)
	RevokeResource(ctx context.Context, resourceType, resourceID, actorID, reason string) (int, error)
}

// ComputerReader reads Computer ownership for authorization.
type ComputerReader interface {
	Get(ctx context.Context, computerID string) (*computertypes.Computer, error)
}

// Access adapts generic grants and Computer ownership to workspace.Access.
type Access struct {
	Grants    GrantAuthorizer
	Computers ComputerReader
}

// NewAccess creates the workspace access adapter.
func NewAccess(grants GrantAuthorizer, computers *computer.Service) *Access {
	return &Access{Grants: grants, Computers: computers}
}

// IsAdmin reports whether the principal is a system administrator.
func (a *Access) IsAdmin(ctx context.Context, p workspace.Principal) bool {
	if role.RoleManager == nil || p.UserID == "" {
		return false
	}
	roleID, err := role.RoleManager.GetUserRole(ctx, p.UserID)
	return err == nil && (roleID == "system:root" || roleID == "system:admin")
}

// AuthorizeWorkspace allows the request when any requested permission is granted.
func (a *Access) AuthorizeWorkspace(ctx context.Context, p workspace.Principal, item *wstypes.Workspace, permissions ...string) error {
	if item == nil {
		return workspace.ErrNotFound
	}
	if p.UserID != "" && item.UserID == p.UserID {
		return nil
	}
	if a == nil || a.Grants == nil {
		return workspace.ErrForbidden
	}
	subject := grant.Subject{UserID: p.UserID, TeamID: p.TeamID}
	for _, permission := range permissions {
		candidates := []string{permission}
		if permission == grant.PermissionShare {
			// Workspace policy: admin/editor can create share links.
			candidates = []string{grant.PermissionShare, "manage", "write"}
		}
		for _, candidate := range candidates {
			decision, err := a.Grants.Authorize(ctx, grant.AccessRequest{
				Subject:     subject,
				Resource:    grant.Resource{Type: grant.ResourceWorkspace, ID: item.ID},
				Permissions: []string{candidate},
			})
			if err == nil && decision.Allowed {
				return nil
			}
		}
	}
	return workspace.ErrForbidden
}

// AuthorizeComputer allows the Computer owner or a use-grant holder.
func (a *Access) AuthorizeComputer(ctx context.Context, p workspace.Principal, computerID string, permissions ...string) error {
	if p.UserID == "" {
		return workspace.ErrForbidden
	}
	if a != nil && a.Computers != nil {
		item, err := a.Computers.Get(ctx, computerID)
		if err == nil && item != nil && item.UserID == p.UserID {
			return nil
		}
	}
	if a == nil || a.Grants == nil {
		return workspace.ErrForbidden
	}
	if len(permissions) == 0 {
		permissions = []string{grant.PermissionUse}
	}
	subject := grant.Subject{UserID: p.UserID, TeamID: p.TeamID}
	for _, permission := range permissions {
		decision, err := a.Grants.Authorize(ctx, grant.AccessRequest{
			Subject:     subject,
			Resource:    grant.Resource{Type: grant.ResourceComputer, ID: computerID},
			Permissions: []string{permission},
		})
		if err == nil && decision.Allowed {
			return nil
		}
	}
	return workspace.ErrForbidden
}

// ListAccessibleWorkspaceIDs returns workspace IDs shared with the principal.
func (a *Access) ListAccessibleWorkspaceIDs(ctx context.Context, p workspace.Principal, permission string, limit int) ([]string, error) {
	if a == nil || a.Grants == nil || p.UserID == "" {
		return nil, nil
	}
	return a.Grants.ListAccessibleIDs(ctx, grant.Subject{UserID: p.UserID, TeamID: p.TeamID}, grant.ResourceWorkspace, permission, limit)
}

// RevokeWorkspaceGrants revokes all active workspace grants.
func (a *Access) RevokeWorkspaceGrants(ctx context.Context, p workspace.Principal, workspaceID string) error {
	if a == nil || a.Grants == nil {
		return nil
	}
	_, err := a.Grants.RevokeResource(ctx, grant.ResourceWorkspace, workspaceID, p.UserID, "workspace deleted")
	return err
}
