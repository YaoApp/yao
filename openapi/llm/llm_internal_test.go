package llm

import (
	"encoding/json"
	"testing"

	yaollm "github.com/yaoapp/yao/llm"
)

func TestPublicProviderOmitsCredentials(t *testing.T) {
	p := yaollm.Provider{ID: 1, Name: "DeepSeek", ProviderID: yaollm.ProviderDeepSeek, API: yaollm.APIOpenAICompletions, BaseURL: "https://api.deepseek.com", APIKey: "secret-key", Headers: yaollm.JSONMap{"Authorization": "Bearer secret"}, Enabled: true, Status: "connected", Scope: yaollm.ScopeSystem}
	view := publicProvider(p)
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, forbidden := range []string{"api_key", "base_url", "headers", "secret"} {
		if contains(text, forbidden) {
			t.Fatalf("provider view leaks %q: %s", forbidden, text)
		}
	}
	if !contains(text, `"provider_id":"deepseek"`) || !contains(text, `"enabled":true`) {
		t.Fatalf("provider view missing fields: %s", text)
	}
}

func TestPublicModelIncludesProvider(t *testing.T) {
	p := yaollm.Provider{Name: "DeepSeek", ProviderID: yaollm.ProviderDeepSeek}
	m := yaollm.Model{ModelID: "deepseek-flash", Name: "DeepSeek Flash", Enabled: true}
	view := publicModel(m, p)
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, expected := range []string{`"model_id":"deepseek-flash"`, `"provider_name":"DeepSeek"`, `"provider_key":"deepseek"`} {
		if !contains(text, expected) {
			t.Fatalf("model view missing %q: %s", expected, text)
		}
	}
	if contains(text, "api_key") || contains(text, "base_url") {
		t.Fatalf("model view leaks credentials: %s", text)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
