package llm

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	yaollm "github.com/yaoapp/yao/llm"
)

func withCatalog(t *testing.T, providers []yaollm.Provider, models map[int][]yaollm.Model) {
	t.Helper()
	oldProviders, oldModels, oldFind, oldResolve := getEnabledProviders, listEnabledModels, findProvider, resolveRoleModel
	getEnabledProviders = func() []yaollm.Provider { return providers }
	listEnabledModels = func(ref int) ([]yaollm.Model, error) { return models[ref], nil }
	findProvider = func(id int) (*yaollm.Provider, bool) {
		for i := range providers {
			if providers[i].ID == id {
				return &providers[i], true
			}
		}
		return nil, false
	}
	resolveRoleModel = func(role, _, _ string) (*yaollm.Provider, *yaollm.Model, error) {
		if role != yaollm.RoleDefault || len(providers) == 0 {
			return nil, nil, errors.New("unbound")
		}
		m := models[providers[0].ID][0]
		return &providers[0], &m, nil
	}
	t.Cleanup(func() {
		getEnabledProviders, listEnabledModels, findProvider, resolveRoleModel = oldProviders, oldModels, oldFind, oldResolve
	})
}

func invoke(t *testing.T, params gin.Params, userID string, fn func(*gin.Context)) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Params = params
	if userID != "" {
		c.Set("__user_id", userID)
	}
	fn(c)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func TestCatalogHandlers(t *testing.T) {
	provider := yaollm.Provider{ID: 3, Name: "DeepSeek", ProviderID: yaollm.ProviderDeepSeek, API: yaollm.APIOpenAICompletions, Enabled: true}
	models := map[int][]yaollm.Model{3: {{ID: 4, ModelID: "deepseek-flash", Name: "DeepSeek Flash", Enabled: true}}}
	withCatalog(t, []yaollm.Provider{provider}, models)

	code, body := invoke(t, nil, "", listModels)
	if code != http.StatusOK || len(body["data"].([]any)) != 1 {
		t.Fatalf("models code=%d body=%+v", code, body)
	}
	code, body = invoke(t, nil, "", listProviders)
	if code != http.StatusOK || len(body["data"].([]any)) != 1 {
		t.Fatalf("providers code=%d body=%+v", code, body)
	}
	code, body = invoke(t, gin.Params{{Key: "id", Value: "3"}}, "", listProviderModels)
	if code != http.StatusOK || len(body["data"].([]any)) != 1 {
		t.Fatalf("provider models code=%d body=%+v", code, body)
	}
	code, _ = invoke(t, gin.Params{{Key: "id", Value: "bad"}}, "", listProviderModels)
	if code != http.StatusBadRequest {
		t.Fatalf("bad id code=%d", code)
	}
	code, _ = invoke(t, gin.Params{{Key: "id", Value: "9"}}, "", listProviderModels)
	if code != http.StatusNotFound {
		t.Fatalf("missing code=%d", code)
	}
	code, body = invoke(t, nil, "u1", listRoles)
	if code != http.StatusOK || len(body["data"].([]any)) != 1 {
		t.Fatalf("roles code=%d body=%+v", code, body)
	}
}

func TestCatalogHandlerErrors(t *testing.T) {
	withCatalog(t, []yaollm.Provider{{ID: 3, Enabled: true}}, map[int][]yaollm.Model{3: nil})
	old := listEnabledModels
	listEnabledModels = func(int) ([]yaollm.Model, error) { return nil, errors.New("db") }
	code, _ := invoke(t, nil, "", listModels)
	if code != http.StatusInternalServerError {
		t.Fatalf("models err code=%d", code)
	}
	code, _ = invoke(t, gin.Params{{Key: "id", Value: "3"}}, "", listProviderModels)
	if code != http.StatusInternalServerError {
		t.Fatalf("provider models err code=%d", code)
	}
	listEnabledModels = old
}
