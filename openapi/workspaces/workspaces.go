// Package workspaces exposes the Workspace module HTTP API.
package workspaces

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	taiworkspace "github.com/yaoapp/tai-golang/workspace"
	"github.com/yaoapp/yao/modules/grant"
	share "github.com/yaoapp/yao/modules/share"
	workspace "github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
	"github.com/yaoapp/yao/openapi/oauth/authorized"
	oauthtypes "github.com/yaoapp/yao/openapi/oauth/types"
	"github.com/yaoapp/yao/openapi/response"
)

// Handler implements /v1/workspaces.
type Handler struct {
	Service      *workspace.Service
	Grants       grant.API
	ShareService *share.Service
	Uploads      *uploadManager
}

// Attach registers Workspace routes.
func Attach(group *gin.RouterGroup, oauthSvc oauthtypes.OAuth, service *workspace.Service, grants grant.API, shareService *share.Service) {
	h := &Handler{Service: service, Grants: grants, ShareService: shareService, Uploads: newUploadManager(64)}
	group.GET("", oauthSvc.Guard, h.List)
	group.POST("", oauthSvc.Guard, h.Create)
	group.POST("/reconcile", oauthSvc.Guard, h.Reconcile)
	group.GET("/:id", oauthSvc.Guard, h.Get)
	group.PATCH("/:id", oauthSvc.Guard, h.Update)
	group.DELETE("/:id", oauthSvc.Guard, h.Delete)

	group.GET("/:id/branches", oauthSvc.Guard, h.ListBranches)
	group.POST("/:id/branches", oauthSvc.Guard, h.CreateBranch)
	group.DELETE("/:id/branches/:name", oauthSvc.Guard, h.DeleteBranch)
	group.POST("/:id/branches/:name/commit", oauthSvc.Guard, h.CommitBranch)
	group.POST("/:id/branches/:name/rollback", oauthSvc.Guard, h.RollbackBranch)
	group.POST("/:id/merge", oauthSvc.Guard, h.Merge)
	group.GET("/:id/branches/:branch/log", oauthSvc.Guard, h.BranchLog)
	group.GET("/:id/history", oauthSvc.Guard, h.History)
	group.GET("/:id/commits/:commit_id", oauthSvc.Guard, h.Commit)

	group.GET("/:id/files", oauthSvc.Guard, h.FileStat)
	group.GET("/:id/files/content", oauthSvc.Guard, h.ReadFile)
	group.PUT("/:id/files/content", oauthSvc.Guard, h.WriteFile)
	group.DELETE("/:id/files", oauthSvc.Guard, h.DeleteFile)
	group.POST("/:id/files/mkdir", oauthSvc.Guard, h.Mkdir)
	group.POST("/:id/files/rename", oauthSvc.Guard, h.Rename)
	group.GET("/:id/files/preview", oauthSvc.Guard, h.ReadFile)
	group.POST("/:id/files/upload-init", oauthSvc.Guard, h.UploadInit)
	group.PUT("/:id/files/upload-chunk", oauthSvc.Guard, h.UploadChunk)
	group.POST("/:id/files/upload-complete", oauthSvc.Guard, h.UploadComplete)
	group.POST("/:id/files/share", oauthSvc.Guard, h.CreateShare)
	group.DELETE("/:id/files/shares/:share_id", oauthSvc.Guard, h.RevokeShare)

	group.GET("/:id/members", oauthSvc.Guard, h.ListMembers)
	group.GET("/:id/grants", oauthSvc.Guard, h.ListGrants)
	group.DELETE("/:id/grants/:grant_id", oauthSvc.Guard, h.RevokeGrant)
}

func (h *Handler) List(c *gin.Context) {
	p, info, ok := principal(c)
	if !ok {
		return
	}
	var listed *bool
	if value := c.Query("listed"); value != "" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			badRequest(c, err)
			return
		}
		listed = &parsed
	}
	page, err := h.Service.List(c.Request.Context(), p, wstypes.Filter{
		ComputerID: c.Query("computer_id"), Scope: c.Query("scope"), Status: c.Query("status"),
		Listed: listed, TeamID: info.TeamID, Page: queryInt(c, "page"), PageSize: queryInt(c, "page_size"),
	})
	if err != nil {
		writeError(c, err)
		return
	}
	public, err := h.publicPage(c.Request.Context(), p, page)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, public)
}

func (h *Handler) Create(c *gin.Context) {
	p, info, ok := principal(c)
	if !ok {
		return
	}
	var req wstypes.CreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	req.TeamID = info.TeamID
	if req.Scope == "" {
		req.Scope = wstypes.ScopeUser
	}
	if req.Visibility == "" {
		req.Visibility = wstypes.VisibilityPrivate
	}
	result, err := h.Service.Create(c.Request.Context(), p, req, workspace.CreateOptions{
		IdempotencyKey: c.GetHeader("Idempotency-Key"), RequestHash: workspace.RequestHash(req),
	})
	if err != nil {
		writeError(c, err)
		return
	}
	if h.Grants != nil {
		_, err = h.Grants.EnsureActive(c.Request.Context(), grant.GrantInput{
			ResourceType: grant.ResourceWorkspace, ResourceID: result.Workspace.ID,
			SubjectType: grant.SubjectUser, SubjectID: p.UserID,
			Permissions: []string{"read", "use", "write", "delete", "manage", grant.PermissionShare},
			GrantedBy:   p.UserID,
		})
		if err != nil {
			writeError(c, err)
			return
		}
	}
	status := http.StatusOK
	if result.Created {
		status = http.StatusCreated
	}
	public, err := h.publicWorkspace(c.Request.Context(), p, result.Workspace)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, status, public)
}

func (h *Handler) Get(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	item, err := h.Service.Get(c.Request.Context(), p, c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	public, err := h.publicWorkspace(c.Request.Context(), p, item)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, public)
}

func (h *Handler) Update(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	var req wstypes.UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	item, err := h.Service.Update(c.Request.Context(), p, c.Param("id"), req)
	if err != nil {
		writeError(c, err)
		return
	}
	public, err := h.publicWorkspace(c.Request.Context(), p, item)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, public)
}

func (h *Handler) Delete(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	if err := h.Service.Delete(c.Request.Context(), p, c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func principal(c *gin.Context) (workspace.Principal, *oauthtypes.AuthorizedInfo, bool) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return workspace.Principal{}, nil, false
	}
	return workspace.Principal{UserID: info.UserID, TeamID: info.TeamID}, info, true
}

func writeError(c *gin.Context, err error) {
	var taiErr *taiworkspace.ErrorResponse
	if errors.As(err, &taiErr) {
		switch taiErr.Code {
		case "NOT_FOUND":
			response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "not_found", ErrorDescription: err.Error()})
		case "CONFLICT", "ALREADY_EXISTS":
			response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "branch_conflict", ErrorDescription: err.Error()})
		case "BAD_REQUEST", "INVALID":
			response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
		default:
			response.RespondWithError(c, http.StatusBadGateway, &response.ErrorResponse{Code: "runtime_error", ErrorDescription: err.Error()})
		}
		return
	}
	switch {
	case errors.Is(err, workspace.ErrNotFound), errors.Is(err, workspace.ErrRuntimeMissing):
		code := "workspace_not_found"
		if errors.Is(err, workspace.ErrRuntimeMissing) {
			code = "workspace_runtime_missing"
		}
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: code, ErrorDescription: err.Error()})
	case errors.Is(err, workspace.ErrForbidden):
		response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "workspace_forbidden", ErrorDescription: err.Error()})
	case errors.Is(err, workspace.ErrInvalid):
		response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
	case errors.Is(err, workspace.ErrConflict), errors.Is(err, workspace.ErrNotReady):
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "workspace_conflict", ErrorDescription: err.Error()})
	case errors.Is(err, workspace.ErrRuntimeUnavailable):
		response.RespondWithError(c, http.StatusServiceUnavailable, &response.ErrorResponse{Code: "tai_unavailable", ErrorDescription: err.Error()})
	case errors.Is(err, workspace.ErrNotSupported):
		response.RespondWithError(c, http.StatusNotImplemented, &response.ErrorResponse{Code: "not_supported", ErrorDescription: err.Error()})
	default:
		response.RespondWithError(c, http.StatusInternalServerError, &response.ErrorResponse{Code: "server_error", ErrorDescription: err.Error()})
	}
}

func badRequest(c *gin.Context, err error) {
	response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
}

func forbidden(c *gin.Context) {
	response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "forbidden", ErrorDescription: "access denied"})
}

func queryInt(c *gin.Context, key string) int {
	value, _ := strconv.Atoi(c.Query(key))
	return value
}

func (h *Handler) Reconcile(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	if !h.Service.IsAdmin(c.Request.Context(), p) {
		forbidden(c)
		return
	}
	var req struct {
		ComputerID string `json:"computer_id"`
	}
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			badRequest(c, err)
			return
		}
	}
	var (
		report workspace.HealthReport
		err    error
	)
	if req.ComputerID != "" {
		report, err = h.Service.HealthCheck(c.Request.Context(), req.ComputerID)
	} else {
		report, err = h.Service.HealthCheckAll(c.Request.Context())
	}
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, report)
}
