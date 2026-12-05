package sessions

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/modules/session"
	"github.com/yaoapp/yao/openapi/response"
)

// BranchDTO is a Session workspace branch.
type BranchDTO struct {
	Name string         `json:"name"`
	Head string         `json:"head,omitempty"`
	Meta map[string]any `json:"meta,omitempty"`
}

// BranchProvider exposes workspace branch operations needed by Session.
type BranchProvider interface {
	List(ctx context.Context, p session.Principal, workspaceID string) ([]BranchDTO, error)
	Get(ctx context.Context, p session.Principal, workspaceID, name string) (*BranchDTO, error)
	Create(ctx context.Context, p session.Principal, workspaceID, name, from string) error
	Delete(ctx context.Context, p session.Principal, workspaceID, name string) error
}

// AttachBranches registers Session branch routes.
func AttachBranches(group *gin.RouterGroup, guard gin.HandlerFunc, service *session.Service, branches BranchProvider) {
	if branches == nil {
		return
	}
	h := &branchHandler{service: service, branches: branches}
	group.GET("/:session_id/branches", guard, h.List)
	group.POST("/:session_id/branches", guard, h.Create)
	group.GET("/:session_id/branches/:name", guard, h.Get)
	group.DELETE("/:session_id/branches/:name", guard, h.Delete)
}

type branchHandler struct {
	service  *session.Service
	branches BranchProvider
}

func (h *branchHandler) session(c *gin.Context) (*session.Session, session.Principal, bool) {
	p, ok := principalOf(c)
	if !ok {
		return nil, p, false
	}
	item, err := h.service.Get(c.Request.Context(), p, c.Param("session_id"))
	if err != nil {
		writeError(c, err)
		return nil, p, false
	}
	return item, p, true
}

func (h *branchHandler) List(c *gin.Context) {
	item, p, ok := h.session(c)
	if !ok {
		return
	}
	items, err := h.branches.List(c.Request.Context(), p, item.WorkspaceID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items})
}

func (h *branchHandler) Create(c *gin.Context) {
	item, p, ok := h.session(c)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
		From string `json:"from"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	if req.Name == "" || req.Name == item.SessionID {
		badRequest(c, errBranchName)
		return
	}
	if req.From == "" {
		req.From = item.SessionID
	}
	if err := h.branches.Create(c.Request.Context(), p, item.WorkspaceID, req.Name, req.From); err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusCreated, gin.H{"name": req.Name, "from": req.From})
}

var errBranchName = branchError("invalid branch name")

type branchError string

func (e branchError) Error() string { return string(e) }

func (h *branchHandler) Get(c *gin.Context) {
	item, p, ok := h.session(c)
	if !ok {
		return
	}
	branch, err := h.branches.Get(c.Request.Context(), p, item.WorkspaceID, c.Param("name"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, branch)
}

func (h *branchHandler) Delete(c *gin.Context) {
	item, p, ok := h.session(c)
	if !ok {
		return
	}
	name := c.Param("name")
	if name == item.SessionID || name == "main" {
		badRequest(c, errBranchName)
		return
	}
	if err := h.branches.Delete(c.Request.Context(), p, item.WorkspaceID, name); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}
