// Package approvals exposes the R-25 approval HTTP API.
package approvals

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/modules/approval"
	"github.com/yaoapp/yao/openapi/oauth/acl/role"
	"github.com/yaoapp/yao/openapi/oauth/authorized"
	oauthtypes "github.com/yaoapp/yao/openapi/oauth/types"
	"github.com/yaoapp/yao/openapi/response"
)

const maxBodyBytes = 1 << 20

// Handler implements /v1/approvals.
type Handler struct {
	Service *approval.Service
}

// Attach registers approval routes.
func Attach(group *gin.RouterGroup, oauthSvc oauthtypes.OAuth, service *approval.Service) {
	h := &Handler{Service: service}
	group.POST("", oauthSvc.Guard, h.Create)
	group.GET("", oauthSvc.Guard, h.List)
	group.GET("/:approval_id", oauthSvc.Guard, h.Get)
	group.POST("/:approval_id/approve", oauthSvc.Guard, h.Approve)
	group.POST("/:approval_id/reject", oauthSvc.Guard, h.Reject)
	group.POST("/:approval_id/cancel", oauthSvc.Guard, h.Cancel)
}

func (h *Handler) Create(c *gin.Context) {
	actor, ok := actorOf(c)
	if !ok {
		return
	}
	if !limitBody(c) {
		return
	}
	var req approval.CreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	dto, err := h.Service.Create(c.Request.Context(), actor, req)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusCreated, dto)
}

func (h *Handler) List(c *gin.Context) {
	actor, ok := actorOf(c)
	if !ok {
		return
	}
	filter := approval.RequestFilter{
		Status:      c.Query("status"),
		TargetType:  c.Query("target_type"),
		TargetID:    c.Query("target_id"),
		RequestType: c.Query("request_type"),
		Action:      c.Query("action"),
		RequestedBy: c.Query("requested_by"),
		TeamID:      c.Query("team_id"),
	}
	filter.Page = queryInt(c, "page")
	filter.PageSize = queryInt(c, "page_size")
	page, err := h.Service.List(c.Request.Context(), actor, filter)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, page)
}

func (h *Handler) Get(c *gin.Context) {
	actor, ok := actorOf(c)
	if !ok {
		return
	}
	dto, err := h.Service.Get(c.Request.Context(), actor, c.Param("approval_id"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, dto)
}

func (h *Handler) Approve(c *gin.Context) {
	h.decide(c, approval.DecisionApprove)
}

func (h *Handler) Reject(c *gin.Context) {
	h.decide(c, approval.DecisionReject)
}

func (h *Handler) decide(c *gin.Context, decision string) {
	actor, ok := actorOf(c)
	if !ok {
		return
	}
	if !limitBody(c) {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			badRequest(c, err)
			return
		}
	}
	dto, err := h.Service.Decide(c.Request.Context(), actor, c.Param("approval_id"), approval.DecisionRequest{Decision: decision, Reason: req.Reason})
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, dto)
}

func (h *Handler) Cancel(c *gin.Context) {
	actor, ok := actorOf(c)
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			badRequest(c, err)
			return
		}
	}
	dto, err := h.Service.Cancel(c.Request.Context(), actor, c.Param("approval_id"), req.Reason)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, dto)
}

func actorOf(c *gin.Context) (approval.Actor, bool) {
	info := authorized.GetInfo(c)
	if info == nil || strings.TrimSpace(info.UserID) == "" {
		response.RespondWithError(c, http.StatusUnauthorized, &response.ErrorResponse{Code: "unauthorized", ErrorDescription: "authentication required"})
		return approval.Actor{}, false
	}
	return approval.Actor{UserID: info.UserID, TeamID: info.TeamID, IsAdmin: isAdmin(c, info.UserID)}, true
}

func isAdmin(c *gin.Context, userID string) bool {
	if role.RoleManager == nil || userID == "" {
		return false
	}
	roleID, err := role.RoleManager.GetUserRole(c.Request.Context(), userID)
	return err == nil && (roleID == "system:root" || roleID == "system:admin")
}

func limitBody(c *gin.Context) bool {
	if c.Request.Body == nil {
		return true
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)
	return true
}

func queryInt(c *gin.Context, key string) int {
	value, _ := strconv.Atoi(c.Query(key))
	return value
}

func badRequest(c *gin.Context, err error) {
	response.RespondWithError(c, http.StatusBadRequest, &response.ErrorResponse{Code: "approval_invalid_request", ErrorDescription: err.Error()})
}

func writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, approval.ErrNotFound):
		respond(c, http.StatusNotFound, "approval_not_found", "approval not found")
	case errors.Is(err, approval.ErrComputerNotFound):
		respond(c, http.StatusNotFound, "computer_not_found", "computer not found")
	case errors.Is(err, approval.ErrWorkspaceNotFound):
		respond(c, http.StatusNotFound, "workspace_not_found", "workspace not found")
	case errors.Is(err, approval.ErrUnsupportedTarget):
		respond(c, http.StatusUnprocessableEntity, "approval_target_unsupported", "approval target type is not supported")
	case errors.Is(err, approval.ErrForbidden):
		respond(c, http.StatusForbidden, "approval_forbidden", "access denied")
	case errors.Is(err, approval.ErrAlreadyPending):
		respond(c, http.StatusConflict, "approval_already_pending", "an approval is already pending")
	case errors.Is(err, approval.ErrNotPending):
		respond(c, http.StatusConflict, "approval_not_pending", "approval is not pending")
	case errors.Is(err, approval.ErrConflict):
		respond(c, http.StatusConflict, "approval_conflict", "approval was modified concurrently")
	case errors.Is(err, approval.ErrFinalizing):
		respond(c, http.StatusConflict, "approval_finalizing", "approval is finalizing")
	case errors.Is(err, approval.ErrFlowNotFound):
		respond(c, http.StatusUnprocessableEntity, "approval_flow_not_found", "approval flow not found")
	case errors.Is(err, approval.ErrFlowInvalid):
		respond(c, http.StatusUnprocessableEntity, "approval_flow_invalid", "approval flow is invalid")
	case errors.Is(err, approval.ErrNoApprovers):
		respond(c, http.StatusUnprocessableEntity, "approval_no_approvers", "approval has no approvers")
	case errors.Is(err, approval.ErrPayloadInvalid):
		respond(c, http.StatusUnprocessableEntity, "approval_payload_invalid", "approval payload is invalid")
	case errors.Is(err, approval.ErrTeamRequired):
		respond(c, http.StatusUnprocessableEntity, "approval_team_required", "approval requires a team")
	case errors.Is(err, approval.ErrApproverUnsupported):
		respond(c, http.StatusUnprocessableEntity, "approval_approver_unsupported", "approver type is not supported")
	case errors.Is(err, approval.ErrRollbackFailed):
		respond(c, http.StatusInternalServerError, "approval_finalize_rollback_failed", "approval finalization rollback failed")
	case errors.Is(err, approval.ErrInvalid):
		respond(c, http.StatusBadRequest, "approval_invalid_request", err.Error())
	default:
		respond(c, http.StatusInternalServerError, "approval_internal_error", "approval operation failed")
	}
}

func respond(c *gin.Context, status int, code, description string) {
	response.RespondWithError(c, status, &response.ErrorResponse{Code: code, ErrorDescription: description})
}
