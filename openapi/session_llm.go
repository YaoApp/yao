package openapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yaoapp/yao/llm"
	"github.com/yaoapp/yao/modules/session"
)

func resolveSessionLLM(_ context.Context, p session.Principal, model, effort string) ([]byte, error) {
	for _, provider := range llm.Global.GetEnabledProviders() {
		models, err := llm.ListEnabledModels(provider.ID)
		if err != nil {
			continue
		}
		for _, item := range models {
			if model != "" && item.ModelID != model {
				continue
			}
			if item.Type != "" && item.Type != llm.ModelTypeChat {
				continue
			}
			payload := map[string]any{
				"primary": map[string]any{
					"provider_id": string(provider.ProviderID),
					"api":         string(provider.API),
					"base_url":    provider.BaseURL,
					"api_key":     provider.APIKey,
					"model":       item.ModelID,
				},
			}
			if effort != "" {
				payload["effort"] = effort
			}
			return json.Marshal(payload)
		}
	}

	if model == "" {
		return nil, nil
	}
	return nil, fmt.Errorf("%w: model %s is not available", session.ErrRuntimeUnavailable, model)
}

// resolveRealtimeProviders fills server-side credentials into the CUI
// RealtimeRequest providers matrix. CUI only sends provider_id/model.
func resolveRealtimeProviders(_ context.Context, _ session.Principal, data map[string]any) error {
	providers, _ := data["providers"].(map[string]any)
	primary, _ := providers["primary"].(map[string]any)
	if primary == nil {
		return nil
	}
	providerID, _ := primary["provider_id"].(string)
	model, _ := primary["model"].(string)
	if primary["api_key"] != nil && primary["api_key"] != "" {
		return nil
	}
	for _, provider := range llm.Global.GetEnabledProviders() {
		if providerID != "" && string(provider.ProviderID) != providerID {
			continue
		}
		models, err := llm.ListEnabledModels(provider.ID)
		if err != nil {
			continue
		}
		for _, item := range models {
			if model != "" && item.ModelID != model {
				continue
			}
			primary["provider_id"] = string(provider.ProviderID)
			primary["api"] = string(provider.API)
			primary["base_url"] = realtimeBaseURL(string(provider.ProviderID), provider.BaseURL)
			primary["api_key"] = provider.APIKey
			if model == "" {
				primary["model"] = item.ModelID
			}
			return nil
		}
	}
	return fmt.Errorf("%w: realtime model %s is not available", session.ErrRuntimeUnavailable, model)
}

func realtimeBaseURL(providerID, base string) string {
	if providerID != "openai" {
		return base
	}
	if base == "" || strings.HasPrefix(base, "https://api.openai.com") || strings.HasPrefix(base, "http://api.openai.com") {
		return "wss://api.openai.com/v1/realtime"
	}
	return base
}
