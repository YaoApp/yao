package workspaces

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/modules/grant"
	"github.com/yaoapp/yao/modules/types"
	"github.com/yaoapp/yao/openapi/oauth"
	"github.com/yaoapp/yao/openapi/response"
)

// WorkspaceMember is a readable member row.
type WorkspaceMember struct {
	SubjectType string   `json:"subject_type"`
	SubjectID   string   `json:"subject_id"`
	Name        string   `json:"name,omitempty"`
	Email       string   `json:"email,omitempty"`
	Role        string   `json:"role"`
	Permissions []string `json:"permissions"`
	Source      string   `json:"source"`
}

func (h *Handler) ListMembers(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	if h.Grants == nil {
		response.RespondWithError(c, http.StatusNotImplemented, &response.ErrorResponse{Code: "not_supported", ErrorDescription: "grant manager is not configured"})
		return
	}
	item, err := h.Service.Check(c.Request.Context(), p, c.Param("id"), "read", "use")
	if err != nil {
		writeError(c, err)
		return
	}
	page, err := h.Grants.List(c.Request.Context(), grant.Filter{
		ResourceType: grant.ResourceWorkspace, ResourceID: item.ID, Status: grant.StatusActive,
		Pagination: types.Pagination{Page: 1, PageSize: 1000},
	})
	if err != nil {
		writeError(c, err)
		return
	}
	members := make([]WorkspaceMember, 0, len(page.Data)+1)
	if item.UserID != "" {
		owner := WorkspaceMember{
			SubjectType: "user", SubjectID: item.UserID, Role: roleOwner,
			Permissions: allWorkspacePermissions(), Source: "owner",
		}
		owner.Name, owner.Email = userIdentity(c.Request.Context(), item.UserID)
		members = append(members, owner)
	}
	for _, g := range page.Data {
		if g.ExpiresAt != nil && !g.ExpiresAt.After(timeNow()) {
			continue
		}
		if g.SubjectType != grant.SubjectUser && g.SubjectType != grant.SubjectTeam {
			continue
		}
		if g.SubjectType == grant.SubjectUser && g.SubjectID == item.UserID {
			continue
		}
		permissions := addDefaultShare(g.Permissions)
		if len(permissions) == 0 {
			continue
		}
		member := WorkspaceMember{
			SubjectType: g.SubjectType, SubjectID: g.SubjectID,
			Role: roleFor(permissions), Permissions: permissions, Source: "grant",
		}
		if g.SubjectType == grant.SubjectUser {
			member.Name, member.Email = userIdentity(c.Request.Context(), g.SubjectID)
		} else {
			member.Name = teamName(c.Request.Context(), g.SubjectID)
		}
		members = append(members, member)
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": members})
}

var timeNow = func() time.Time { return time.Now().UTC() }

func userIdentity(ctx context.Context, userID string) (string, string) {
	if oauth.OAuth == nil {
		return userID, ""
	}
	provider, err := oauth.OAuth.GetUserProvider()
	if err != nil || provider == nil {
		return userID, ""
	}
	raw, err := provider.GetUser(ctx, userID)
	if err != nil || raw == nil {
		return userID, ""
	}
	name := valueString(raw, "name")
	if name == "" {
		name = valueString(raw, "nickname")
	}
	if name == "" {
		name = userID
	}
	return name, valueString(raw, "email")
}

func teamName(ctx context.Context, teamID string) string {
	if oauth.OAuth == nil {
		return teamID
	}
	provider, err := oauth.OAuth.GetUserProvider()
	if err != nil || provider == nil {
		return teamID
	}
	raw, err := provider.GetTeam(ctx, teamID)
	if err != nil || raw == nil {
		return teamID
	}
	if name := valueString(raw, "name"); name != "" {
		return name
	}
	return teamID
}

func valueString(raw maps.MapStrAny, key string) string {
	if raw == nil {
		return ""
	}
	value, ok := raw[key]
	if !ok || value == nil {
		return ""
	}
	return fmt.Sprint(value)
}
