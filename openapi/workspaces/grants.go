package workspaces

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/modules/grant"
	commontypes "github.com/yaoapp/yao/modules/types"
	"github.com/yaoapp/yao/openapi/response"
)

func (h *Handler) ListGrants(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	id := c.Param("id")
	if _, err := h.Service.Check(c.Request.Context(), p, id, "manage"); err != nil {
		writeError(c, err)
		return
	}
	if h.Grants == nil {
		response.RespondWithError(c, http.StatusNotImplemented, &response.ErrorResponse{Code: "not_supported", ErrorDescription: "grant manager is not configured"})
		return
	}
	page, err := h.Grants.List(c.Request.Context(), grant.Filter{
		ResourceType: grant.ResourceWorkspace, ResourceID: id, Status: grant.StatusActive,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, page)
}

func (h *Handler) RevokeGrant(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	if _, err := h.Service.Check(c.Request.Context(), p, c.Param("id"), "manage"); err != nil {
		writeError(c, err)
		return
	}
	if h.Grants == nil {
		response.RespondWithError(c, http.StatusNotImplemented, &response.ErrorResponse{Code: "not_supported", ErrorDescription: "grant manager is not configured"})
		return
	}
	page, err := h.Grants.List(c.Request.Context(), grant.Filter{
		ResourceType: grant.ResourceWorkspace, ResourceID: c.Param("id"), Status: grant.StatusActive,
		Pagination: commontypes.Pagination{Page: 1, PageSize: 1000},
	})
	if err != nil {
		writeError(c, err)
		return
	}
	found := false
	for _, item := range page.Data {
		if item.ID == c.Param("grant_id") {
			found = true
			break
		}
	}
	if !found {
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "grant_not_found", ErrorDescription: "grant not found for this workspace"})
		return
	}
	if _, err := h.Grants.Revoke(c.Request.Context(), c.Param("grant_id"), p.UserID, "workspace grant revoked"); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}
