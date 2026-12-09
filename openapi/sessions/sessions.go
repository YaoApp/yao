// Package sessions exposes the Yao-owned Session API.
package sessions

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/modules/session"
	"github.com/yaoapp/yao/openapi/oauth/authorized"
	"github.com/yaoapp/yao/openapi/response"
)

// Handler implements /v1/sessions.
type Handler struct {
	Service *session.Service
}

// Attach registers Session REST routes.
func Attach(group *gin.RouterGroup, oauthGuard gin.HandlerFunc, service *session.Service) {
	h := &Handler{Service: service}
	group.POST("", oauthGuard, h.Create)
	group.GET("", oauthGuard, h.List)
	group.GET("/:session_id", oauthGuard, h.Get)
	group.PATCH("/:session_id", oauthGuard, h.Update)
	group.DELETE("/:session_id", oauthGuard, h.Delete)
	group.POST("/:session_id/resume", oauthGuard, h.Resume)
	group.GET("/:session_id/turns", oauthGuard, h.ListTurns)
	group.GET("/:session_id/turns/:turn_id", oauthGuard, h.GetTurn)
	group.GET("/:session_id/messages", oauthGuard, h.Messages)
	group.GET("/:session_id/realtime/tasks", oauthGuard, h.RealtimeTasks)
}

func principalOf(c *gin.Context) (session.Principal, bool) {
	info := authorized.GetInfo(c)
	if info == nil || strings.TrimSpace(info.UserID) == "" {
		response.RespondWithError(c, http.StatusUnauthorized, &response.ErrorResponse{Code: "auth_required", ErrorDescription: "authentication required"})
		return session.Principal{}, false
	}
	return session.Principal{UserID: info.UserID, TeamID: info.TeamID}, true
}

func (h *Handler) Create(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	var req session.CreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	item, err := h.Service.Create(c.Request.Context(), p, req)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusCreated, gin.H{"session": item})
}

func (h *Handler) List(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	page, size := queryInt(c, "page"), queryInt(c, "page_size")
	items, total, err := h.Service.List(c.Request.Context(), p, session.SessionFilter{ComputerID: c.Query("computer_id"), Status: c.Query("status"), Page: page, PageSize: size})
	if err != nil {
		writeError(c, err)
		return
	}
	page, size = normalize(page, size)
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items, "total": total, "page": page, "page_size": size})
}

func (h *Handler) Get(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	item, err := h.Service.Get(c.Request.Context(), p, c.Param("session_id"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"session": item})
}

func (h *Handler) Update(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	var req session.UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	item, err := h.Service.Update(c.Request.Context(), p, c.Param("session_id"), req)
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"session": item})
}

func (h *Handler) Delete(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	if err := h.Service.Delete(c.Request.Context(), p, c.Param("session_id")); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func (h *Handler) Resume(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	item, err := h.Service.Resume(c.Request.Context(), p, c.Param("session_id"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"session": item})
}

func (h *Handler) ListTurns(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	if _, err := h.Service.Get(c.Request.Context(), p, c.Param("session_id")); err != nil {
		writeError(c, err)
		return
	}
	items, total, err := h.Service.ListTurns(c.Request.Context(), c.Param("session_id"), session.TurnFilter{Before: c.Query("cursor"), Limit: queryInt(c, "limit"), IncludeRunning: c.Query("include") == "running"})
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items, "total": total})
}

func (h *Handler) GetTurn(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	if _, err := h.Service.Get(c.Request.Context(), p, c.Param("session_id")); err != nil {
		writeError(c, err)
		return
	}
	item, err := h.Service.GetTurn(c.Request.Context(), c.Param("session_id"), c.Param("turn_id"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"turn": item})
}

func (h *Handler) Messages(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	if _, err := h.Service.Get(c.Request.Context(), p, c.Param("session_id")); err != nil {
		writeError(c, err)
		return
	}
	page, err := h.Service.MessagesPage(c.Request.Context(), c.Param("session_id"), queryInt(c, "limit"), c.Query("before"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": page.Messages, "has_more": page.HasMore, "next_before": page.NextBefore, "last_seq": page.LastSeq})
}

func writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, session.ErrNotFound):
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "session_not_found", ErrorDescription: "session not found"})
	case errors.Is(err, session.ErrForbidden):
		response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "session_forbidden", ErrorDescription: "access denied"})
	case errors.Is(err, session.ErrConflict):
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "session_conflict", ErrorDescription: err.Error()})
	case errors.Is(err, session.ErrRuntimeUnavailable):
		response.RespondWithError(c, http.StatusBadGateway, &response.ErrorResponse{Code: "runtime_unavailable", ErrorDescription: err.Error()})
	default:
		response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
	}
}
func badRequest(c *gin.Context, err error) {
	response.RespondWithError(c, http.StatusBadRequest, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
}
func queryInt(c *gin.Context, key string) int { value, _ := strconv.Atoi(c.Query(key)); return value }
func normalize(page, size int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	return page, size
}

func (h *Handler) RealtimeTasks(c *gin.Context) {
	p, ok := principalOf(c)
	if !ok {
		return
	}
	items, err := h.Service.ListRealtimeTasks(c.Request.Context(), p, c.Param("session_id"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items})
}
