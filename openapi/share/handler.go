// Package share exposes the generic share capability API.
package share

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/modules/share"
	"github.com/yaoapp/yao/openapi/oauth/authorized"
	"github.com/yaoapp/yao/openapi/oauth/types"
	"github.com/yaoapp/yao/openapi/response"
)

// Handler exposes generic share endpoints.
type Handler struct {
	Service *share.Service
}

// Attach registers /v1/shares. Public routes intentionally have no OAuth guard.
func Attach(group *gin.RouterGroup, oauthSvc types.OAuth, service *share.Service) {
	h := &Handler{Service: service}
	group.POST("", oauthSvc.Guard, h.Create)
	group.DELETE("/:id", oauthSvc.Guard, h.Revoke)
	group.GET("/:token/content", h.Content)
	group.GET("/:token", h.Meta)
}

type createRequest struct {
	ResourceType  string         `json:"resource_type" binding:"required"`
	ResourceID    string         `json:"resource_id" binding:"required"`
	ResourceRef   string         `json:"resource_ref"`
	ExpiresInDays int            `json:"expires_in_days"`
	Metadata      map[string]any `json:"metadata"`
}

type createResponse struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (h *Handler) Create(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "forbidden", ErrorDescription: "login required"})
		return
	}
	var req createRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
		return
	}
	days := req.ExpiresInDays
	if days == 0 {
		days = 7
	}
	if days < 0 {
		response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: "expires_in_days must be positive"})
		return
	}
	expiresAt := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
	raw, _ := json.Marshal(req)
	sum := sha256.Sum256(raw)
	item, err := h.Service.Create(c.Request.Context(), share.CreateRequest{
		Principal: share.Principal{UserID: info.UserID, TeamID: info.TeamID},
		Resource:  share.Resource{Type: req.ResourceType, ID: req.ResourceID, Ref: req.ResourceRef},
		ExpiresAt: expiresAt, IdempotencyKey: c.GetHeader("Idempotency-Key"),
		RequestHash: hex.EncodeToString(sum[:]), Metadata: req.Metadata,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, createResponse{
		ID: item.ID, URL: publicURL(c, item.OTPCode), ExpiresAt: item.ExpiresAt,
	})
}

func (h *Handler) Meta(c *gin.Context) {
	item, err := h.Service.Resolve(c.Request.Context(), c.Param("token"))
	if err != nil {
		notFound(c)
		return
	}
	out := gin.H{"id": item.ID, "expires_at": item.ExpiresAt}
	if item.Metadata != nil {
		out["filename"] = item.Metadata["filename"]
		out["content_type"] = item.Metadata["content_type"]
		out["size"] = item.Metadata["size"]
	}
	response.RespondWithSuccess(c, http.StatusOK, out)
}

func (h *Handler) Content(c *gin.Context) {
	reader, info, err := h.Service.Open(c.Request.Context(), c.Param("token"))
	if err != nil {
		notFound(c)
		return
	}
	defer reader.Close()
	if info.ContentType != "" {
		c.Header("Content-Type", info.ContentType)
	}
	if info.Filename != "" {
		c.Header("Content-Disposition", "attachment; filename*=UTF-8''"+filepath.Base(info.Filename))
	}
	if seeker, ok := reader.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, info.Filename, time.Now(), seeker)
		return
	}
	_, _ = io.Copy(c.Writer, reader)
}

func (h *Handler) Revoke(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "forbidden", ErrorDescription: "login required"})
		return
	}
	if err := h.Service.Revoke(c.Request.Context(), share.Principal{UserID: info.UserID, TeamID: info.TeamID}, c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func publicURL(c *gin.Context, token string) string {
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

func notFound(c *gin.Context) {
	response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "share_not_found", ErrorDescription: "share not found"})
}

func writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, share.ErrNotFound), errors.Is(err, share.ErrInactive):
		notFound(c)
	case errors.Is(err, share.ErrForbidden):
		response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "share_forbidden", ErrorDescription: err.Error()})
	case errors.Is(err, share.ErrPending):
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "share_pending", ErrorDescription: err.Error()})
	case errors.Is(err, share.ErrConflict):
		response.RespondWithError(c, http.StatusConflict, &response.ErrorResponse{Code: "share_conflict", ErrorDescription: err.Error()})
	case errors.Is(err, share.ErrInvalid):
		response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
	default:
		response.RespondWithError(c, http.StatusInternalServerError, &response.ErrorResponse{Code: "server_error", ErrorDescription: err.Error()})
	}
}
