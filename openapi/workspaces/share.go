package workspaces

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	shareapi "github.com/yaoapp/yao/modules/share"
	workspace "github.com/yaoapp/yao/modules/workspace"
	"github.com/yaoapp/yao/openapi/response"
)

type workspaceShareRequest struct {
	Path          string `json:"path" binding:"required"`
	ExpiresInDays int    `json:"expires_in_days"`
}

type workspaceShareResponse struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (h *Handler) CreateShare(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	if h.ShareService == nil {
		response.RespondWithError(c, http.StatusNotImplemented, &response.ErrorResponse{Code: "not_supported", ErrorDescription: "share service is not configured"})
		return
	}
	var req workspaceShareRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	filePath, err := cleanFilePath(req.Path, true)
	if err != nil {
		badRequest(c, err)
		return
	}
	branch := c.Query("branch")
	if branch == "" {
		branch = "main"
	}
	days := req.ExpiresInDays
	if days == 0 {
		days = 7
	}
	if days != 1 && days != 7 && days != 30 {
		response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: "expires_in_days must be 1, 7, or 30"})
		return
	}
	raw := []byte(branch + ":" + filePath)
	sum := sha256.Sum256(raw)
	ref := branch + ":" + filePath
	expiresAt := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
	item, err := h.ShareService.Create(c.Request.Context(), shareapi.CreateRequest{
		Principal: shareapi.Principal{UserID: p.UserID, TeamID: p.TeamID},
		Resource:  shareapi.Resource{Type: workspaceFileResource, ID: c.Param("id"), Ref: ref},
		ExpiresAt: expiresAt, IdempotencyKey: c.GetHeader("Idempotency-Key"),
		RequestHash: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		writeShareError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, workspaceShareResponse{
		ID: item.ID, URL: workspacePublicURL(c, item.OTPCode), ExpiresAt: item.ExpiresAt,
	})
}

func (h *Handler) RevokeShare(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	if h.ShareService == nil {
		response.RespondWithError(c, http.StatusNotImplemented, &response.ErrorResponse{Code: "not_supported", ErrorDescription: "share service is not configured"})
		return
	}
	if _, err := h.Service.Check(c.Request.Context(), p, c.Param("id"), "share", "manage"); err != nil {
		writeError(c, err)
		return
	}
	if err := h.ShareService.Revoke(c.Request.Context(), shareapi.Principal{UserID: p.UserID, TeamID: p.TeamID}, c.Param("share_id")); err != nil {
		writeShareError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func workspacePublicURL(c *gin.Context, token string) string {
	host := c.GetHeader("X-Forwarded-Host")
	if host == "" {
		host = c.Request.Host
	}
	scheme := c.GetHeader("X-Forwarded-Proto")
	if scheme == "" {
		scheme = "http"
		if c.Request.TLS != nil {
			scheme = "https"
		}
	}
	return strings.TrimRight(scheme+"://"+host, "/") + "/v1/shares/" + token + "/content"
}

func writeShareError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, shareapi.ErrNotFound), errors.Is(err, shareapi.ErrInactive):
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "share_not_found", ErrorDescription: err.Error()})
	case errors.Is(err, shareapi.ErrForbidden):
		response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "share_forbidden", ErrorDescription: err.Error()})
	case errors.Is(err, shareapi.ErrPending):
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "share_pending", ErrorDescription: err.Error()})
	case errors.Is(err, shareapi.ErrConflict):
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "share_conflict", ErrorDescription: err.Error()})
	case errors.Is(err, shareapi.ErrInvalid):
		response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
	case errors.Is(err, workspace.ErrForbidden):
		response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "workspace_forbidden", ErrorDescription: err.Error()})
	default:
		writeError(c, err)
	}
}
