# LLM Catalog API

**Audience:** frontend engineers and coding agents building the Session Input / ModelEffortPicker.

**Scope:** the read-only LLM catalog backed by `yao/llm`: providers, enabled models, and resolved role bindings. Provider credentials and endpoint URLs are never returned.

> **Environment:** see [Environment and API endpoints](../environment.md). All URLs are relative to the operator-provided base URL, for example `https://<your-yao-host>/v1`.

**Related:** [Session API](session-api.md) · [Web authentication](../auth/web.md) · [Desktop authentication](../auth/desktop.md).

**Status:** written against Yao `main` on 2026-12-06.

---

## 1. Authorization

Use the normal Yao Bearer token or authenticated first-party cookie. The catalog is read-only and available to every authenticated user; no LLM-specific scope or administrator role is required.

---

## 2. Model catalog

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/v1/llm/models` | all enabled models grouped flat, with provider fields |
| `GET` | `/v1/llm/providers` | enabled providers, credentials omitted |
| `GET` | `/v1/llm/providers/{id}/models` | enabled models under one provider |
| `GET` | `/v1/llm/roles` | resolved role bindings for the current user/team |

### 2.1 List all models

```http
GET /v1/llm/models
```

```json
{
  "data": [
    {
      "id": 12,
      "provider_ref": 3,
      "model_id": "deepseek-flash",
      "name": "DeepSeek Flash",
      "type": "chat",
      "family": "deepseek",
      "enabled": true,
      "context_window": 128000,
      "max_output_tokens": 8192,
      "supports_images": false,
      "supports_tool_use": true,
      "reasoning": true,
      "streaming": true,
      "input": ["text"],
      "max_thinking": "high",
      "provider_name": "DeepSeek",
      "provider_key": "deepseek"
    }
  ]
}
```

- Only enabled providers and enabled models are returned.
- `provider_name` and `provider_key` are added by the catalog; all other fields come from `yao/llm.Model`.
- `model_id` is the value to pass to `POST /v1/sessions` as `model`.
- `max_thinking` is the maximum reasoning level supported by the model.
- The response never contains `api_key`, `base_url`, or request headers.

### 2.2 List providers

```http
GET /v1/llm/providers
```

```json
{
  "data": [
    {
      "id": 3,
      "name": "DeepSeek",
      "provider_id": "deepseek",
      "api": "openai-completions",
      "enabled": true,
      "status": "connected",
      "scope": "system"
    }
  ]
}
```

Use the numeric `id` with `GET /v1/llm/providers/{id}/models`.

### 2.3 List provider models

```http
GET /v1/llm/providers/3/models
```

Returns the same model shape as `/v1/llm/models`, limited to one provider.

### 2.4 List resolved roles

```http
GET /v1/llm/roles
```

```json
{
  "data": [
    {
      "role": "default",
      "provider": {"id": 3, "name": "DeepSeek", "provider_id": "deepseek"},
      "model": {"model_id": "deepseek-flash", "name": "DeepSeek Flash"}
    }
  ]
}
```

Role bindings use the `yao/llm` three-level cascade: user > team > system. Unbound roles are omitted. Provider credentials are omitted.

---

## 3. CUI integration

Celadon currently calls:

```text
/v1/llm/v2/models
```

Change the model list call to:

```text
/v1/llm/models
```

and keep using the existing `data` array and `LlmModel` fields:

```ts
const body = await request<{ data: LlmModel[] }>('/v1/llm/models')
return body.data
```

The model picker should use `model_id` as the Session `model` value. Effort options should respect `max_thinking` when present; do not use legacy connector IDs or `default_connector`.

Do not use the legacy `/v1/llm/model-groups` endpoint; it belongs to the removed connector architecture.

---

## 4. Errors

| HTTP | code | Meaning |
|---|---|---|
| 400 | `llm_unavailable` | invalid provider id or malformed request |
| 401 | — | missing/expired authentication |
| 403 | `forbidden` | authenticated caller is denied by a deployment policy |
| 404 | `llm_unavailable` | provider not found or disabled |
| 503 | `llm_unavailable` | LLM registry is not initialized |

---

## 5. UAT data

The catalog returns whatever is configured in:

```text
__yao.llm.provider
__yao.llm.model
__yao.llm.role_binding
```

API keys must be configured through the environment or administration path; they are never returned by this API.
