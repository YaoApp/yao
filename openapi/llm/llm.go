// Package llm exposes the read-only model catalog backed by yao/llm.
//
// These routes are intentionally separate from the legacy connector-based
// v1 LLM API. Provider credentials are never returned.
package llm

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	yaollm "github.com/yaoapp/yao/llm"
	"github.com/yaoapp/yao/openapi/oauth/authorized"
	oauthTypes "github.com/yaoapp/yao/openapi/oauth/types"
	"github.com/yaoapp/yao/openapi/response"
)

var (
	getEnabledProviders = func() []yaollm.Provider {
		if yaollm.Global == nil {
			return nil
		}
		return yaollm.Global.GetEnabledProviders()
	}
	listEnabledModels = func(providerRef int) ([]yaollm.Model, error) {
		return yaollm.ListEnabledModels(providerRef)
	}
	findProvider = func(id int) (*yaollm.Provider, bool) {
		if yaollm.Global == nil {
			return nil, false
		}
		return yaollm.Global.FindProvider(id)
	}
	resolveRoleModel = func(role, teamID, userID string) (*yaollm.Provider, *yaollm.Model, error) {
		return yaollm.Global.ResolveRoleModel(role, teamID, userID)
	}
)

// Attach registers the LLM catalog under /v1/llm.
func Attach(group *gin.RouterGroup, oauth oauthTypes.OAuth) {
	group.Use(oauth.Guard)
	group.GET("/models", listModels)
	group.GET("/providers", listProviders)
	group.GET("/providers/:id/models", listProviderModels)
	group.GET("/roles", listRoles)
}

// ModelView is a model with its provider display fields. It deliberately
// embeds the public llm.Model fields only; provider credentials are excluded.
type ModelView struct {
	yaollm.Model
	ProviderName string            `json:"provider_name"`
	ProviderKey  yaollm.ProviderID `json:"provider_key"`
}

// ProviderView is the public provider metadata returned by the catalog.
type ProviderView struct {
	ID         int               `json:"id"`
	Name       string            `json:"name"`
	ProviderID yaollm.ProviderID `json:"provider_id"`
	API        yaollm.API        `json:"api"`
	Enabled    bool              `json:"enabled"`
	Status     string            `json:"status,omitempty"`
	Scope      yaollm.Scope      `json:"scope,omitempty"`
	TeamID     string            `json:"team_id,omitempty"`
	UserID     string            `json:"user_id,omitempty"`
}

func publicProvider(p yaollm.Provider) ProviderView {
	return ProviderView{
		ID: p.ID, Name: p.Name, ProviderID: p.ProviderID, API: p.API,
		Enabled: p.Enabled, Status: p.Status, Scope: p.Scope,
		TeamID: p.TeamID, UserID: p.UserID,
	}
}

func publicModel(m yaollm.Model, p yaollm.Provider) ModelView {
	return ModelView{Model: m, ProviderName: p.Name, ProviderKey: p.ProviderID}
}

// listModels returns every enabled Model under every enabled Provider.
func listModels(c *gin.Context) {
	items := make([]ModelView, 0)
	for _, provider := range getEnabledProviders() {
		models, err := listEnabledModels(provider.ID)
		if err != nil {
			respondError(c, http.StatusInternalServerError, "failed to list llm models")
			return
		}
		for _, model := range models {
			items = append(items, publicModel(model, provider))
		}
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items})
}

// listProviders returns enabled provider metadata without credentials.
func listProviders(c *gin.Context) {
	providers := getEnabledProviders()
	items := make([]ProviderView, 0, len(providers))
	for _, provider := range providers {
		items = append(items, publicProvider(provider))
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items})
}

// listProviderModels returns enabled models under one provider.
func listProviderModels(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		respondError(c, http.StatusBadRequest, "invalid provider id")
		return
	}
	provider, ok := findProvider(id)
	if !ok || !provider.Enabled {
		respondError(c, http.StatusNotFound, "provider not found")
		return
	}
	models, err := listEnabledModels(provider.ID)
	if err != nil {
		respondError(c, http.StatusInternalServerError, "failed to list llm models")
		return
	}
	items := make([]ModelView, 0, len(models))
	for _, model := range models {
		items = append(items, publicModel(model, *provider))
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items})
}

// roleView is a resolved role binding for the current caller.
type roleView struct {
	Role     string       `json:"role"`
	Provider ProviderView `json:"provider"`
	Model    yaollm.Model `json:"model"`
}

var catalogRoles = []string{
	yaollm.RoleDefault,
	yaollm.RoleHeavy,
	yaollm.RoleLight,
	yaollm.RoleVision,
	yaollm.RoleAudio,
	yaollm.RoleEmbedding,
	yaollm.RoleDecision,
}

// listRoles returns the resolved role bindings for the current user/team.
func listRoles(c *gin.Context) {
	info := authorized.GetInfo(c)
	teamID, userID := "", ""
	if info != nil {
		teamID = info.TeamID
		userID = info.UserID
	}
	items := make([]roleView, 0, len(catalogRoles))
	for _, role := range catalogRoles {
		provider, model, err := resolveRoleModel(role, teamID, userID)
		if err != nil {
			continue
		}
		items = append(items, roleView{Role: role, Provider: publicProvider(*provider), Model: *model})
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"data": items})
}

func respondError(c *gin.Context, status int, description string) {
	response.RespondWithError(c, status, &response.ErrorResponse{
		Code:             "llm_unavailable",
		ErrorDescription: description,
	})
}
