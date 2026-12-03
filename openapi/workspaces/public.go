package workspaces

import (
	"context"
	"sort"
	"time"

	"github.com/yaoapp/yao/modules/grant"
	workspace "github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
)

const (
	roleOwner  = "owner"
	roleAdmin  = "admin"
	roleEditor = "editor"
	roleViewer = "viewer"
)

var workspacePermissionOrder = []string{
	"read", "use", "write", "delete", "manage", grant.PermissionShare,
}

func allWorkspacePermissions() []string {
	return append([]string{}, workspacePermissionOrder...)
}

func addDefaultShare(permissions []string) []string {
	has := func(value string) bool {
		for _, item := range permissions {
			if item == value {
				return true
			}
		}
		return false
	}
	out := append([]string{}, permissions...)
	if (has("manage") || has("write")) && !has(grant.PermissionShare) {
		out = append(out, grant.PermissionShare)
	}
	return canonicalPermissions(out)
}

func canonicalPermissions(permissions []string) []string {
	seen := map[string]bool{}
	for _, item := range permissions {
		if item != "" {
			seen[item] = true
		}
	}
	out := make([]string, 0, len(seen))
	for _, item := range workspacePermissionOrder {
		if seen[item] {
			out = append(out, item)
			delete(seen, item)
		}
	}
	extra := make([]string, 0, len(seen))
	for item := range seen {
		extra = append(extra, item)
	}
	sort.Strings(extra)
	return append(out, extra...)
}

func roleFor(permissions []string) string {
	has := func(value string) bool {
		for _, item := range permissions {
			if item == value {
				return true
			}
		}
		return false
	}
	switch {
	case has("manage"):
		return roleAdmin
	case has("write"):
		return roleEditor
	case has("read"), has("use"):
		return roleViewer
	default:
		return ""
	}
}

// PublicWorkspace is the HTTP response shape with caller-specific fields.
type PublicWorkspace struct {
	ID              string                                `json:"id"`
	Name            string                                `json:"name"`
	Description     string                                `json:"description,omitempty"`
	Scope           string                                `json:"scope"`
	Visibility      string                                `json:"visibility"`
	ComputerID      string                                `json:"computer_id"`
	Status          string                                `json:"status"`
	Position        int                                   `json:"position"`
	Pinned          bool                                  `json:"pinned"`
	Listed          bool                                  `json:"listed"`
	Metadata        map[string]any                        `json:"metadata,omitempty"`
	Owner           string                                `json:"owner"`
	CurrentUserRole string                                `json:"current_user_role"`
	Permissions     []string                              `json:"permissions"`
	I18n            map[string]wstypes.LocalizedWorkspace `json:"__i18n,omitempty"`
	CreatedAt       time.Time                             `json:"created_at,omitempty"`
	UpdatedAt       time.Time                             `json:"updated_at,omitempty"`
}

// PublicPage is the list response with caller-specific Workspace fields.
type PublicPage struct {
	Data     []PublicWorkspace `json:"data"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
	Total    int               `json:"total"`
}

func publicMetadata(metadata map[string]any) map[string]any {
	if metadata == nil {
		return nil
	}
	out := map[string]any{}
	for key, value := range metadata {
		if key != "" && key[0] == '_' {
			continue
		}
		out[key] = value
	}
	return out
}

func (h *Handler) accessForItems(ctx context.Context, p workspace.Principal, items []wstypes.Workspace) (map[string][2]interface{}, error) {
	out := map[string][2]interface{}{}
	if len(items) == 0 {
		return out, nil
	}
	admin := h.Service.IsAdmin(ctx, p)
	ids := make([]string, 0, len(items))
	owner := map[string]bool{}
	for i := range items {
		item := &items[i]
		ids = append(ids, item.ID)
		if item.UserID != "" && item.UserID == p.UserID {
			owner[item.ID] = true
			if h.Grants != nil {
				if _, err := h.Grants.EnsureActive(ctx, grant.GrantInput{
					ResourceType: grant.ResourceWorkspace, ResourceID: item.ID,
					SubjectType: grant.SubjectUser, SubjectID: p.UserID,
					Permissions: []string{"read", "use", "write", "delete", "manage", grant.PermissionShare},
					GrantedBy:   p.UserID,
				}); err != nil {
					return nil, err
				}
			}
		}
	}
	var decisions map[string]grant.Decision
	if !admin && h.Grants != nil {
		var err error
		decisions, err = h.Grants.AuthorizeMany(ctx, grant.Subject{UserID: p.UserID, TeamID: p.TeamID}, grant.ResourceWorkspace, ids, workspacePermissionOrder...)
		if err != nil {
			return nil, err
		}
	}
	for _, item := range items {
		if owner[item.ID] {
			out[item.ID] = [2]interface{}{roleOwner, allWorkspacePermissions()}
			continue
		}
		if admin {
			out[item.ID] = [2]interface{}{roleAdmin, allWorkspacePermissions()}
			continue
		}
		permissions := []string{}
		if decision, ok := decisions[item.ID]; ok {
			permissions = decision.Permissions
		}
		permissions = addDefaultShare(permissions)
		out[item.ID] = [2]interface{}{roleFor(permissions), permissions}
	}
	return out, nil
}

func (h *Handler) publicWorkspace(ctx context.Context, p workspace.Principal, item *wstypes.Workspace) (*PublicWorkspace, error) {
	if item == nil {
		return nil, nil
	}
	access, err := h.accessForItems(ctx, p, []wstypes.Workspace{*item})
	if err != nil {
		return nil, err
	}
	accessValue := access[item.ID]
	role, _ := accessValue[0].(string)
	permissions, _ := accessValue[1].([]string)
	return &PublicWorkspace{
		ID: item.ID, Name: item.Name, Description: item.Description,
		Scope: item.Scope, Visibility: item.Visibility, ComputerID: item.ComputerID,
		Status: item.Status, Position: item.Position, Pinned: item.Pinned, Listed: item.Listed,
		Metadata: publicMetadata(item.Metadata), Owner: item.UserID,
		CurrentUserRole: role, Permissions: permissions, I18n: item.I18n,
		CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
	}, nil
}

func (h *Handler) publicPage(ctx context.Context, p workspace.Principal, page wstypes.Page) (PublicPage, error) {
	out := PublicPage{Page: page.Page, PageSize: page.PageSize, Total: page.Total}
	access, err := h.accessForItems(ctx, p, page.Data)
	if err != nil {
		return out, err
	}
	out.Data = make([]PublicWorkspace, 0, len(page.Data))
	for i := range page.Data {
		item := &page.Data[i]
		value := access[item.ID]
		role, _ := value[0].(string)
		permissions, _ := value[1].([]string)
		out.Data = append(out.Data, PublicWorkspace{
			ID: item.ID, Name: item.Name, Description: item.Description,
			Scope: item.Scope, Visibility: item.Visibility, ComputerID: item.ComputerID,
			Status: item.Status, Position: item.Position, Pinned: item.Pinned, Listed: item.Listed,
			Metadata: publicMetadata(item.Metadata), Owner: item.UserID,
			CurrentUserRole: role, Permissions: permissions, I18n: item.I18n,
			CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
		})
	}
	return out, nil
}
