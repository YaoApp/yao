package workspaces

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/gou/model"
	taiws "github.com/yaoapp/tai-golang/types"
	workspace "github.com/yaoapp/yao/modules/workspace"
	"github.com/yaoapp/yao/openapi/response"
)

type branchRequest struct {
	Name string         `json:"name"`
	From string         `json:"from"`
	Meta map[string]any `json:"meta"`
}

func (h *Handler) ListBranches(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	handle, err := h.open(c, p, workspace.AccessRead, "main")
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	items, err := handle.ListBranches(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, items)
}

func (h *Handler) CreateBranch(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	var req branchRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Name == "" {
		badRequest(c, errors.New("name is required"))
		return
	}
	if req.Name == "main" {
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "branch_conflict", ErrorDescription: "main branch cannot be created"})
		return
	}
	handle, err := h.open(c, p, workspace.AccessWrite, "main")
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	if _, err := handle.CreateBranch(c.Request.Context(), req.Name, req.From, req.Meta); err != nil {
		writeError(c, err)
		return
	}
	items, err := handle.ListBranches(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	for _, item := range items {
		if item.Name == req.Name {
			response.RespondWithSuccess(c, http.StatusCreated, item)
			return
		}
	}
	response.RespondWithSuccess(c, http.StatusCreated, gin.H{"name": req.Name})
}

func (h *Handler) DeleteBranch(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	name := c.Param("name")
	if name == "main" {
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "branch_conflict", ErrorDescription: "main branch cannot be deleted"})
		return
	}
	active, err := h.hasActiveSession(c.Request.Context(), c.Param("id"), name)
	if err != nil {
		writeError(c, err)
		return
	}
	if active {
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "session_branch_active", ErrorDescription: "branch is in use by an active session"})
		return
	}
	handle, err := h.open(c, p, workspace.AccessWrite, "main")
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	if err := handle.DeleteBranch(c.Request.Context(), name); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func (h *Handler) CommitBranch(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	name := c.Param("name")
	handle, err := h.open(c, p, workspace.AccessWrite, name)
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	branch, err := handle.GetBranch(c.Request.Context(), name)
	if err != nil {
		writeError(c, err)
		return
	}
	commit, err := branch.Commit(c.Request.Context(), req.Message)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, commit)
}

func (h *Handler) RollbackBranch(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	var req struct {
		CommitID string `json:"commit_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.CommitID == "" {
		badRequest(c, errors.New("commit_id is required"))
		return
	}
	name := c.Param("name")
	handle, err := h.open(c, p, workspace.AccessWrite, name)
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	branch, err := handle.GetBranch(c.Request.Context(), name)
	if err != nil {
		writeError(c, err)
		return
	}
	if err := branch.Rollback(c.Request.Context(), req.CommitID); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func (h *Handler) Merge(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	var req struct {
		From         string `json:"from"`
		Into         string `json:"into"`
		DeleteSource bool   `json:"delete_source"`
		Message      string `json:"message"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.From == "" {
		badRequest(c, errors.New("from is required"))
		return
	}
	if req.Into == "" {
		req.Into = "main"
	}
	if req.DeleteSource {
		active, err := h.hasActiveSession(c.Request.Context(), c.Param("id"), req.From)
		if err != nil {
			writeError(c, err)
			return
		}
		if active {
			response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "session_branch_active", ErrorDescription: "source branch is in use by an active session"})
			return
		}
	}
	handle, err := h.open(c, p, workspace.AccessWrite, "main")
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	result, err := handle.Merge(c.Request.Context(), req.From, req.Into, taiws.MergeOptions{DeleteSource: req.DeleteSource, Message: req.Message})
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, result)
}

func (h *Handler) BranchLog(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	handle, err := h.open(c, p, workspace.AccessRead, "main")
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	history, err := handle.LoadHistory(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	items, err := history.BranchLog(c.Param("branch"), taiws.LogOptions{Limit: queryInt(c, "limit")})
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, items)
}

func (h *Handler) History(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	handle, err := h.open(c, p, workspace.AccessRead, "main")
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	history, err := handle.LoadHistory(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	items, err := history.Query(taiws.HistoryOptions{Limit: queryInt(c, "limit")})
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, items)
}

func (h *Handler) Commit(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	handle, err := h.open(c, p, workspace.AccessRead, "main")
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	item, err := handle.GetCommit(c.Request.Context(), c.Param("commit_id"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, item)
}

func (h *Handler) open(c *gin.Context, p workspace.Principal, mode workspace.AccessMode, branch string) (*workspace.Handle, error) {
	return h.Service.Open(c.Request.Context(), p, c.Param("id"), workspace.OpenOptions{Branch: branch, Mode: mode})
}

func (h *Handler) hasActiveSession(ctx context.Context, workspaceID, branch string) (bool, error) {
	m := model.Select("__yao.sessions")
	if m == nil {
		return false, nil
	}
	rows, err := m.Get(model.QueryParam{Wheres: []model.QueryWhere{
		{Column: "workspace_id", Value: workspaceID},
		{Column: "session_id", Value: branch},
		{Column: "status", OP: "in", Value: []string{"pending", "queued", "running", "waiting"}},
	}})
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}
