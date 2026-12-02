// Package computers exposes the Computer module HTTP API.
package computers

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/config"
	"github.com/yaoapp/yao/modules/computer"
	"github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	taocomputer "github.com/yaoapp/yao/modules/tao/computer"
	"github.com/yaoapp/yao/openapi/audit"
	oauth "github.com/yaoapp/yao/openapi/oauth"
	"github.com/yaoapp/yao/openapi/oauth/acl/role"
	"github.com/yaoapp/yao/openapi/oauth/authorized"
	oauthtypes "github.com/yaoapp/yao/openapi/oauth/types"
	"github.com/yaoapp/yao/openapi/response"
	taipkg "github.com/yaoapp/yao/tai"
)

// CloudReleaser releases the upstream cloud resource before Yao deletes a
// cloud Computer. Implementations are injected by the composition root so the
// generic Computer module does not depend on Tao.
type CloudReleaser interface {
	Release(context.Context, *types.Computer) error
}

// CloudTaskCanceler coordinates cloud task cancellation with the shared Tao
// runtime. The same service instance that owns the worker implements it.
type CloudTaskCanceler interface {
	CancelForComputer(ctx context.Context, computerID, reason string) (int, error)
	WaitForComputerTasks(ctx context.Context, computerID string, timeout time.Duration) error
	ArchiveTasksForComputer(ctx context.Context, computerID string) (int, error)
}

const cloudTaskCancelTimeout = 30 * time.Second

// CloudLifecycle groups optional cloud lifecycle dependencies used by the
// Computer API. Local Computers do not use them.
type CloudLifecycle struct {
	TaskCanceler CloudTaskCanceler
	Reconnector  CloudReconnector
	StatusReader CloudStatusReader
}

// CloudReconnector restarts Tai for an existing cloud Computer. It returns the
// same ReconnectResult shape as local reconnect, without node_token.
type CloudReconnector interface {
	ReconnectCloud(ctx context.Context, info *oauthtypes.AuthorizedInfo, computer *types.Computer) (*types.ReconnectResult, error)
}

// CloudStatusReader fetches the live Tao state for a cloud Computer.
type CloudStatusReader interface {
	CloudStatus(ctx context.Context, computer *types.Computer) (*types.CloudStatus, error)
}

// GrantReader is the read side of access_grants needed by Computer visibility.
type GrantReader interface {
	ListAccessibleIDs(ctx context.Context, subject grant.Subject, resourceType string, permission string, limit int) ([]string, error)
	Authorize(ctx context.Context, req grant.AccessRequest) (grant.Decision, error)
}

// GrantManager extends the read side with the revocation needed by resource
// deletion.
type GrantManager interface {
	GrantReader
	RevokeResource(ctx context.Context, resourceType, resourceID, actorID, reason string) (int, error)
}

// WorkspaceCascade removes Workspace metadata and runtime resources when a
// Computer is deleted. It is optional so local test/one-off handlers do not
// need the Workspace module.
type WorkspaceCascade interface {
	CountByComputer(ctx context.Context, computerID string) (int, error)
	DeleteByComputer(ctx context.Context, userID, teamID, computerID string, skipRuntime bool) (int, error)
}

// Handler implements /v1/computers.
type Handler struct {
	Service          *computer.Service
	Grants           GrantManager
	CloudReleaser    CloudReleaser
	CloudTasks       CloudTaskCanceler
	CloudReconnector CloudReconnector
	CloudStatus      CloudStatusReader
	WorkspaceCascade WorkspaceCascade
}

// Attach registers Computer routes and creates the default Computer service.
func Attach(group *gin.RouterGroup, oauthSvc oauthtypes.OAuth, releaser CloudReleaser) {
	service := computer.New().WithTokens(oauth.OAuth)
	if config.Conf.Tai.Server.Enabled == "true" {
		service.WithTaiNodeProvider(taipkg.ComputerProvider{})
	}
	AttachWithService(group, oauthSvc, service, grant.New(), releaser, CloudLifecycle{})
}

// AttachWithService registers Computer routes with shared Computer and Grant services.
func AttachWithService(group *gin.RouterGroup, oauthSvc oauthtypes.OAuth, service *computer.Service, grants GrantManager, releaser CloudReleaser, cloud CloudLifecycle) *Handler {
	h := &Handler{Service: service, Grants: grants, CloudReleaser: releaser, CloudTasks: cloud.TaskCanceler, CloudReconnector: cloud.Reconnector, CloudStatus: cloud.StatusReader}
	group.GET("", oauthSvc.Guard, h.List)
	group.POST("/connect", oauthSvc.Guard, h.Connect)
	group.GET("/:computer_id", oauthSvc.Guard, h.Get)
	group.GET("/:computer_id/status", oauthSvc.Guard, h.Status)
	group.PATCH("/:computer_id", oauthSvc.Guard, h.Update)
	group.DELETE("/:computer_id", oauthSvc.Guard, h.Delete)
	group.POST("/:computer_id/disconnect", oauthSvc.Guard, h.Disconnect)
	group.POST("/:computer_id/reconnect", oauthSvc.Guard, h.Reconnect)
	group.POST("/:computer_id/renew", oauthSvc.Guard, h.Renew)
	group.GET("/:computer_id/workspaces", oauthSvc.Guard, h.Workspaces)
	group.GET("/:computer_id/runtimes", oauthSvc.Guard, h.Runtimes)
	group.GET("/:computer_id/containers", oauthSvc.Guard, h.Containers)
	return h
}

func (h *Handler) List(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	if isAdmin(c.Request.Context(), info.UserID) {
		filter := types.ListFilter{Page: queryInt(c, "page"), PageSize: queryInt(c, "page_size")}
		items, err := h.Service.List(c.Request.Context(), filter)
		if err != nil {
			serverError(c, err)
			return
		}
		response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items})
		return
	}
	items, err := h.visibleComputers(c.Request.Context(), info)
	if err != nil {
		serverError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": paginateComputers(items, queryInt(c, "page"), queryInt(c, "page_size"))})
}

func (h *Handler) Connect(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	var req types.ConnectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	if req.Visibility == types.VisibilityGlobal && !isAdmin(c.Request.Context(), info.UserID) {
		forbidden(c)
		return
	}
	if (req.LeaseSource != "" || req.LeaseExpiresAt != nil) && !isAdmin(c.Request.Context(), info.UserID) {
		forbidden(c)
		return
	}
	req.Scope = types.ScopeUser
	req.UserID = info.UserID
	if info.TeamID != "" {
		req.Scope = types.ScopeTeam
		req.TeamID = info.TeamID
	}
	result, err := h.Service.Connect(c.Request.Context(), req)
	if err != nil {
		if errors.Is(err, computer.ErrInvalid) {
			badRequest(c, err)
			return
		}
		serverError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, result)
}

func (h *Handler) Get(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	item, err := h.Service.Get(c.Request.Context(), c.Param("computer_id"))
	if err != nil {
		notFoundOrError(c, err)
		return
	}
	if !h.canView(c.Request.Context(), info, item) {
		forbidden(c)
		return
	}
	item = h.applyCloudStatus(c.Request.Context(), item)
	response.RespondWithSuccess(c, http.StatusOK, item)
}

// Status returns only the Computer runtime status for event-loss fallback polling.
func (h *Handler) Status(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	item, err := h.Service.Get(c.Request.Context(), c.Param("computer_id"))
	if err != nil {
		notFoundOrError(c, err)
		return
	}
	if !h.canView(c.Request.Context(), info, item) {
		forbidden(c)
		return
	}
	item = h.applyCloudStatus(c.Request.Context(), item)
	payload := gin.H{"computer_id": item.ID, "status": item.Status}
	if item.ProviderStatus != "" {
		payload["provider_status"] = item.ProviderStatus
	}
	if item.ProviderLastError != "" {
		payload["provider_last_error"] = item.ProviderLastError
	}
	if item.ProviderExpiresAt != nil {
		payload["provider_expires_at"] = item.ProviderExpiresAt
	}
	response.RespondWithSuccess(c, http.StatusOK, payload)
}

func (h *Handler) Update(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	item, err := h.Service.Get(c.Request.Context(), c.Param("computer_id"))
	if err != nil {
		notFoundOrError(c, err)
		return
	}
	if !canManage(c.Request.Context(), info, item) {
		forbidden(c)
		return
	}
	var req types.UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	if req.Visibility != nil && *req.Visibility == types.VisibilityGlobal && !isAdmin(c.Request.Context(), info.UserID) {
		forbidden(c)
		return
	}
	updated, err := h.Service.Update(c.Request.Context(), item.ID, req)
	if err != nil {
		if errors.Is(err, computer.ErrInvalid) {
			badRequest(c, err)
			return
		}
		serverError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, updated)
}

func (h *Handler) Delete(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	item, err := h.Service.Get(c.Request.Context(), c.Param("computer_id"))
	if err != nil {
		if errors.Is(err, computer.ErrNotFound) {
			// DELETE is idempotent: an already deleted/unknown id has no
			// resource left to release.
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		notFoundOrError(c, err)
		return
	}
	if !canManage(c.Request.Context(), info, item) {
		forbidden(c)
		return
	}
	ctx := c.Request.Context()
	if item.ProviderType == "cloud" && h.CloudTasks != nil {
		if _, err := h.CloudTasks.CancelForComputer(ctx, item.ID, "computer deleted"); err != nil {
			serverError(c, err)
			return
		}
		if err := h.CloudTasks.WaitForComputerTasks(ctx, item.ID, cloudTaskCancelTimeout); err != nil {
			if errors.Is(err, taocomputer.ErrCloudTaskCancelTimeout) {
				lifecycleError(c, http.StatusServiceUnavailable, "cloud_task_cancel_timeout", err)
				return
			}
			serverError(c, err)
			return
		}
	}
	// Release the cloud instance before revoking the credential. The task is
	// already terminal, so no new provisioning can race this deletion.
	if item.ProviderType == "cloud" {
		if h.CloudReleaser == nil {
			response.RespondWithError(c, http.StatusServiceUnavailable, &response.ErrorResponse{
				Code: "cloud_release_unavailable", ErrorDescription: "cloud resource releaser is not configured",
			})
			return
		}
		releaseErr := h.CloudReleaser.Release(ctx, item)
		h.recordCloudReleaseAudit(ctx, item, info, releaseErr)
		if releaseErr != nil {
			if providerErrorResponse(c, http.StatusBadGateway, "cloud_release_failed", releaseErr) {
				return
			}
			response.RespondWithError(c, http.StatusBadGateway, &response.ErrorResponse{
				Code: "cloud_release_failed", ErrorDescription: releaseErr.Error(),
			})
			return
		}
	}
	if h.WorkspaceCascade != nil {
		skipRuntime := item.ProviderType == "cloud"
		deleted, err := h.WorkspaceCascade.DeleteByComputer(ctx, info.UserID, info.TeamID, item.ID, skipRuntime)
		audit.Record(audit.Entry{
			Operation: "computer.workspace_cascade", Category: "computer", Severity: "high",
			UserID: info.UserID, TeamID: info.TeamID,
			TargetResource: item.ID, ResourceType: "computer", Source: "openapi",
			Success: err == nil, Details: map[string]any{"deleted": deleted, "skip_runtime": skipRuntime},
		})
		if err != nil {
			serverError(c, err)
			return
		}
	}
	if err := h.Service.RevokeNodeToken(ctx, item.ID); err != nil {
		lifecycleError(c, http.StatusBadGateway, "node_token_failed", err)
		return
	}
	if err := h.Service.CloseTransport(ctx, item.ID); err != nil {
		lifecycleError(c, http.StatusBadGateway, "transport_close_failed", err)
		return
	}
	if h.Grants == nil {
		response.RespondWithError(c, http.StatusInternalServerError, &response.ErrorResponse{
			Code: "grant_revoke_unavailable", ErrorDescription: "grant manager is not configured",
		})
		return
	}
	if _, err := h.Grants.RevokeResource(ctx, grant.ResourceComputer, item.ID, info.UserID, "computer deleted"); err != nil {
		lifecycleError(c, http.StatusInternalServerError, "grant_revoke_failed", err)
		return
	}
	if item.ProviderType == "cloud" && h.CloudTasks != nil {
		if _, err := h.CloudTasks.ArchiveTasksForComputer(ctx, item.ID); err != nil {
			serverError(c, err)
			return
		}
	}
	if err := h.Service.DeleteRecord(ctx, item.ID); err != nil {
		if errors.Is(err, computer.ErrNotFound) {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		serverError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func (h *Handler) Renew(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	item, err := h.Service.Get(c.Request.Context(), c.Param("computer_id"))
	if err != nil {
		notFoundOrError(c, err)
		return
	}
	if !canManage(c.Request.Context(), info, item) {
		forbidden(c)
		return
	}
	var req struct {
		ExpiresAt      *time.Time `json:"expires_at"`
		Duration       string     `json:"duration"`
		LeaseSource    string     `json:"lease_source"`
		IssueNodeToken bool       `json:"issue_node_token"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	renew := types.RenewLeaseRequest{ExpiresAt: req.ExpiresAt, LeaseSource: req.LeaseSource, IssueNodeToken: req.IssueNodeToken}
	if req.Duration != "" {
		d, err := time.ParseDuration(req.Duration)
		if err != nil {
			badRequest(c, err)
			return
		}
		renew.Duration = d
	}
	result, err := h.Service.Renew(c.Request.Context(), item.ID, renew)
	if err != nil {
		if errors.Is(err, computer.ErrInvalid) {
			badRequest(c, err)
			return
		}
		serverError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, result)
}

func (h *Handler) Disconnect(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	item, err := h.Service.Get(c.Request.Context(), c.Param("computer_id"))
	if err != nil {
		notFoundOrError(c, err)
		return
	}
	if !canManage(c.Request.Context(), info, item) {
		forbidden(c)
		return
	}
	if err := h.Service.Disconnect(c.Request.Context(), item.ID); err != nil {
		serverError(c, err)
		return
	}
	// Cloud Disconnect cancels the provisioning task and waits for it to stop,
	// but deliberately keeps the Tao instance for a later Reconnect/Delete.
	if item.ProviderType == "cloud" && h.CloudTasks != nil {
		// Persistence failures are retried inside the canceller. The Computer
		// status is already disconnected, so proceed to wait/retry rather than
		// returning before the task can be cancelled.
		_, _ = h.CloudTasks.CancelForComputer(c.Request.Context(), item.ID, "disconnected by user")
		if err := h.CloudTasks.WaitForComputerTasks(c.Request.Context(), item.ID, cloudTaskCancelTimeout); err != nil {
			if errors.Is(err, taocomputer.ErrCloudTaskCancelTimeout) {
				// Retry cancellation once. The Computer is already disconnected;
				// a transient persistence failure must not make the same task
				// permanently un-cancelable.
				_, _ = h.CloudTasks.CancelForComputer(c.Request.Context(), item.ID, "disconnected by user (retry)")
				if retryErr := h.CloudTasks.WaitForComputerTasks(c.Request.Context(), item.ID, 5*time.Second); retryErr == nil {
					err = nil
				}
			}
			if err != nil {
				if errors.Is(err, taocomputer.ErrCloudTaskCancelTimeout) {
					lifecycleError(c, http.StatusServiceUnavailable, "cloud_task_cancel_timeout", err)
					return
				}
				serverError(c, err)
				return
			}
		}
	}
	updated, _ := h.Service.Get(c.Request.Context(), item.ID)
	response.RespondWithSuccess(c, http.StatusOK, updated)
}

func (h *Handler) Reconnect(c *gin.Context) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	item, err := h.Service.Get(c.Request.Context(), c.Param("computer_id"))
	if err != nil {
		notFoundOrError(c, err)
		return
	}
	if !canManage(c.Request.Context(), info, item) {
		forbidden(c)
		return
	}
	if item.ProviderType == "cloud" && h.CloudReconnector != nil {
		result, err := h.CloudReconnector.ReconnectCloud(c.Request.Context(), info, item)
		if err != nil {
			switch {
			case errors.Is(err, taocomputer.ErrCloudTaskInProgress):
				lifecycleError(c, http.StatusConflict, "cloud_task_in_progress", err)
			case errors.Is(err, taocomputer.ErrCloudInstanceReleased):
				lifecycleError(c, http.StatusConflict, "cloud_instance_released", err)
			case errors.Is(err, taocomputer.ErrCloudStartFailed):
				if !providerErrorResponse(c, http.StatusBadGateway, "cloud_start_failed", err) {
					lifecycleError(c, http.StatusBadGateway, "cloud_start_failed", err)
				}
			default:
				serverError(c, err)
			}
			return
		}
		response.RespondWithSuccess(c, http.StatusOK, result)
		return
	}
	result, err := h.Service.Reconnect(c.Request.Context(), item.ID)
	if err != nil {
		if errors.Is(err, computer.ErrNotSupported) {
			response.RespondWithError(c, http.StatusNotImplemented, &response.ErrorResponse{
				Code: "not_supported", ErrorDescription: err.Error(),
			})
			return
		}
		serverError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, result)
}

func (h *Handler) Workspaces(c *gin.Context) {
	h.queryList(c, func(id string) (interface{}, error) { return h.Service.ListWorkspaces(c.Request.Context(), id) })
}

func (h *Handler) Runtimes(c *gin.Context) {
	h.queryList(c, func(id string) (interface{}, error) { return h.Service.ListRuntimes(c.Request.Context(), id) })
}

func (h *Handler) Containers(c *gin.Context) {
	h.queryList(c, func(id string) (interface{}, error) { return h.Service.ListContainers(c.Request.Context(), id) })
}

func (h *Handler) queryList(c *gin.Context, load func(string) (interface{}, error)) {
	info := authorized.GetInfo(c)
	if info == nil || info.UserID == "" {
		forbidden(c)
		return
	}
	item, err := h.Service.Get(c.Request.Context(), c.Param("computer_id"))
	if err != nil {
		notFoundOrError(c, err)
		return
	}
	if !h.canView(c.Request.Context(), info, item) {
		forbidden(c)
		return
	}
	value, err := load(item.ID)
	if err != nil {
		if errors.Is(err, computer.ErrNotSupported) {
			response.RespondWithError(c, http.StatusNotImplemented, &response.ErrorResponse{Code: "not_supported", ErrorDescription: err.Error()})
			return
		}
		serverError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, value)
}

func (h *Handler) visibleComputers(ctx context.Context, info *oauthtypes.AuthorizedInfo) ([]types.Computer, error) {
	own, err := h.Service.List(ctx, types.ListFilter{UserID: info.UserID, TeamID: info.TeamID})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]types.Computer, len(own))
	for _, item := range own {
		if info.TeamID != "" && item.TeamID != info.TeamID {
			continue
		}
		byID[item.ID] = item
	}
	if h.Grants != nil {
		ids, err := h.Grants.ListAccessibleIDs(ctx, grant.Subject{UserID: info.UserID, TeamID: info.TeamID}, grant.ResourceComputer, grant.PermissionUse, 1000)
		if err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			shared, err := h.Service.List(ctx, types.ListFilter{IDs: ids})
			if err != nil {
				return nil, err
			}
			for _, item := range shared {
				if info.TeamID != "" && item.TeamID != info.TeamID {
					continue
				}
				byID[item.ID] = item
			}
		}
	}
	items := make([]types.Computer, 0, len(byID))
	for _, item := range byID {
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].ID > items[j].ID
		}
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	return items, nil
}

func paginateComputers(items []types.Computer, page, pageSize int) []types.Computer {
	if page <= 0 {
		return items
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	start := (page - 1) * pageSize
	if start >= len(items) {
		return []types.Computer{}
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

func (h *Handler) canView(ctx context.Context, info *oauthtypes.AuthorizedInfo, item *types.Computer) bool {
	if canManage(ctx, info, item) {
		return true
	}
	if h.Grants == nil || info == nil || item == nil {
		return false
	}
	decision, err := h.Grants.Authorize(ctx, grant.AccessRequest{
		Subject:     grant.Subject{UserID: info.UserID, TeamID: info.TeamID},
		Resource:    grant.Resource{Type: grant.ResourceComputer, ID: item.ID},
		Permissions: []string{grant.PermissionUse},
	})
	return err == nil && decision.Allowed
}

func canManage(ctx context.Context, info *oauthtypes.AuthorizedInfo, item *types.Computer) bool {
	if info == nil || item == nil {
		return false
	}
	if item.UserID == info.UserID {
		return true
	}
	return isAdmin(ctx, info.UserID)
}

func isAdmin(ctx context.Context, userID string) bool {
	if role.RoleManager == nil || userID == "" {
		return false
	}
	roleID, err := role.RoleManager.GetUserRole(ctx, userID)
	return err == nil && (roleID == "system:root" || roleID == "system:admin")
}

func queryInt(c *gin.Context, key string) int {
	value, _ := strconv.Atoi(c.Query(key))
	return value
}

func badRequest(c *gin.Context, err error) {
	response.RespondWithError(c, http.StatusBadRequest, &response.ErrorResponse{Code: response.ErrInvalidRequest.Code, ErrorDescription: err.Error()})
}

func forbidden(c *gin.Context) {
	response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "forbidden", ErrorDescription: "access denied"})
}

func notFoundOrError(c *gin.Context, err error) {
	if errors.Is(err, computer.ErrNotFound) {
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "not_found", ErrorDescription: "computer not found"})
		return
	}
	serverError(c, err)
}

// applyCloudStatus refreshes a cloud Computer from Tao. Provider outages or
// billing blocks fall back to the persisted local status so a status refresh
// cannot take the whole Computer API down.
func (h *Handler) applyCloudStatus(ctx context.Context, item *types.Computer) *types.Computer {
	if item == nil || item.ProviderType != "cloud" || item.InstanceID == "" || h.CloudStatus == nil {
		return item
	}
	status, err := h.CloudStatus.CloudStatus(ctx, item)
	if err != nil || status == nil {
		return item
	}
	item.ProviderStatus = status.Status
	item.ProviderLastError = status.LastError
	item.ProviderExpiresAt = status.ExpiresAt
	// Disconnect is an explicit user state. Provider running/stopped/pending
	// must not turn it back into online/provisioning.
	if item.Status == types.StatusDisconnected || item.Status == types.StatusReleased {
		return item
	}
	switch status.Status {
	case "pending":
		item.Status = types.StatusProvisioning
	case "running":
		if item.Status != types.StatusDisconnected && item.Status != types.StatusReleased {
			item.Status = types.StatusOnline
		}
	case "stopped":
		if item.Status != types.StatusDisconnected {
			item.Status = types.StatusSuspended
		}
	case "error":
		item.Status = types.StatusError
	case "deleted":
		item.Status = types.StatusReleased
	}
	return item
}

// providerErrorResponse writes the R-39 provider error contract when err
// contains a Tao provider diagnostic. It returns false for non-provider errors
// so callers can keep their existing fallback code.
func providerErrorResponse(c *gin.Context, fallbackStatus int, fallbackCode string, err error) bool {
	var providerErr *taocomputer.ProviderError
	if !errors.As(err, &providerErr) {
		return false
	}
	code := providerErr.StableCode()
	status := fallbackStatus
	if providerErr.Operation == "reconnect" && code == taocomputer.ProviderErrorInsufficientCredit {
		status = http.StatusPaymentRequired
	}
	description := "cloud provider rejected the operation"
	switch code {
	case taocomputer.ProviderErrorInsufficientCredit:
		description = "cloud provider rejected the operation: insufficient balance"
	case taocomputer.ProviderErrorUnauthorized:
		description = "cloud provider rejected the operation: authorization failed"
	case taocomputer.ProviderErrorNotFound:
		description = "cloud provider rejected the operation: instance not found"
	case taocomputer.ProviderErrorRateLimited:
		description = "cloud provider rate limited the operation"
	case taocomputer.ProviderErrorUnavailable:
		description = "cloud provider is unavailable"
	case taocomputer.ProviderErrorReleaseFailed:
		description = "cloud provider failed to release the instance"
	case taocomputer.ProviderErrorStartFailed:
		description = "cloud provider failed to start the instance"
	}
	response.RespondWithError(c, status, &response.ErrorResponse{
		Code:             code,
		ErrorDescription: description,
		Provider: &oauthtypes.ProviderErrorDetails{
			Status: providerErr.Status, Code: providerErr.Code, Message: providerErr.Message,
		},
		InstanceID: providerErr.InstanceID,
		TaskID:     providerErr.TaskID,
	})
	return true
}

func (h *Handler) recordCloudReleaseAudit(ctx context.Context, item *types.Computer, info *oauthtypes.AuthorizedInfo, releaseErr error) {
	if item == nil {
		return
	}
	entry := audit.Entry{
		Operation: "computer.cloud_release", Category: "computer", Severity: "high",
		UserID: info.UserID, TeamID: info.TeamID,
		TargetResource: item.ID, ResourceType: "computer", Source: "openapi",
		Success: releaseErr == nil,
		Details: map[string]any{
			"instance_id": item.InstanceID,
			"reason":      "delete",
		},
	}
	if releaseErr != nil {
		entry.ErrorMessage = releaseErr.Error()
		var providerErr *taocomputer.ProviderError
		if errors.As(releaseErr, &providerErr) {
			entry.Details["provider_status"] = providerErr.Status
			entry.Details["provider_code"] = providerErr.Code
			entry.Details["provider_message"] = providerErr.Message
		}
	}
	audit.Record(entry)
}

func lifecycleError(c *gin.Context, status int, code string, err error) {
	response.RespondWithError(c, status, &response.ErrorResponse{Code: code, ErrorDescription: err.Error()})
}

func serverError(c *gin.Context, err error) {
	response.RespondWithError(c, http.StatusInternalServerError, &response.ErrorResponse{Code: "server_error", ErrorDescription: err.Error()})
}
