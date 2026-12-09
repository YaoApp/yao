# Computer API Inventory

**Audience:** Web/desktop/mobile frontend engineers and coding agents implementing Computer UI or a host-side Tai agent.

**Purpose:** a single list of the Yao Computer and Tai transport endpoints used by the integration guide.

> **Environment:** see [Environment and API endpoints](../environment.md). All URLs are relative to the operator-provided base URL, for example `https://<your-yao-host>`; the transport discovery endpoint is at the site root, not under `/v1`.

**Related:** [Workspace API](workspace-api.md) · [Computer connections](computer-connections.md) · [Web authentication](../auth/web.md) · [Desktop authentication](../auth/desktop.md) · [Mobile authentication](../auth/mobile.md).

**Status:** written against Yao `main` on 2026-11-17.

---

## 1. Transport discovery

| Method | Endpoint | Auth | Purpose |
| --- | --- | --- | --- |
| `GET` | `/.well-known/yao-transport` | Public | discover the Tai transport port and protocols |

Example:

```json
{
  "transport_port": 6099,
  "protocols": ["HTTP/2", "HTTP/3"],
  "version": "yao"
}
```

The value is deployment-specific. The frontend does not connect to the transport port directly; the host-side Tai node does.

---

## 2. Computer management

All `/v1/computers` endpoints require a signed-in user session or a bearer access token.

| Method | Endpoint | Auth | Purpose | Success |
| --- | --- | --- | --- | --- |
| `GET` | `/v1/computers` | User | list Computers owned by the caller or shared through an active access grant; admins: all | `200`, `{"data":[...]}` |
| `POST` | `/v1/computers/connect` | User | create a Computer and issue a node token | `200`, `ConnectResult` |
| `GET` | `/v1/computers/{computer_id}` | Owner/admin/active grant | get one Computer; cloud status is refreshed from Tao | `200`, `Computer` |
| `GET` | `/v1/computers/{computer_id}/status` | Owner/admin/active grant | runtime status, with live Tao refresh for cloud Computers | `200`, `{computer_id,status,provider_*}` |
| `POST` | `/v1/tao/computers` | User | enqueue cloud purchase/provision task | `202`, `{task_id,status}` |
| `GET` | `/v1/tao/computers/tasks/{task_id}` | User | cloud task status | `200`, task |
| `GET` | `/v1/products` | User | live Tao sellable products | `200`, `{data:[...]}` |
| `PATCH` | `/v1/computers/{computer_id}` | Owner/admin | rename or change visibility | `200`, `Computer` |
| `DELETE` | `/v1/computers/{computer_id}` | Owner/admin | delete Computer; cancel cloud task, release cloud instance, revoke token/grants | `204`, no body |
| `POST` | `/v1/computers/{computer_id}/disconnect` | Owner/admin | intentionally disconnect; cloud task is canceled but instance is retained | `200`, `Computer` |
| `POST` | `/v1/computers/{computer_id}/reconnect` | Owner/admin | local: host bootstrap payload; cloud: restart existing instance | `200`, `ReconnectResult` |
| `POST` | `/v1/computers/{computer_id}/renew` | Owner/admin | extend or restore a lease | `200`, lease result |
| `GET` | `/v1/computers/{computer_id}/workspaces` | Owner/admin/active grant | list node workspaces | `200` or `501 not_supported` |
| `GET` | `/v1/computers/{computer_id}/runtimes` | Owner/admin/active grant | list node runtimes | `200` or `501 not_supported` |
| `GET` | `/v1/computers/{computer_id}/containers` | Owner/admin/active grant | list containers | `501 not_supported` in the current Tai SDK |

### 2.1 Create

```http
POST /v1/computers/connect
Content-Type: application/json

{
  "name": "My computer",
  "data_dir": "/path/on/host",
  "visibility": "private"
}
```

The response is direct JSON; important fields include (the example `server` is a placeholder):


```json
{
  "computer": {"id": "cmp_...", "node_id": "node-...", "status": "pending"},
  "computer_id": "cmp_...",
  "node_id": "node-...",
  "node_token": "<one-time node token>",
  "expires_at": "...",
  "server": "http://<yao-host>:<port>",
  "transport_port": 6099,
  "protocols": ["HTTP/2", "HTTP/3"]
}
```

`server` is currently built from `YAO_HOST`/`YAO_PORT` and is always formatted as `http://<host>:<port>`. If Yao listens on `0.0.0.0`, the value is a loopback URL and must be replaced with a reachable deployment URL (for example, the HTTPS public URL) by a host on another machine. There is no separate public-URL override in this response path.

`node_token` is a secret for the Tai node, not for the browser UI. Pass it to the host agent and never store or log it in the UI.

`lease_source` and `lease_expires_at` are administrator-only inputs. `visibility=global` is administrator-only.

### 2.2 List and detail

```http
GET /v1/computers?page=1&page_size=20
```

List response is wrapped in `data`:

```json
{"data": [{"id": "cmp_...", "node_id": "node-...", "status": "online"}]}
```

Detail `GET /v1/computers/{id}` returns one Computer directly. For cloud
Computers, Yao refreshes Tao state before responding; optional live fields are:

```json
{
  "status": "suspended",
  "provider_status": "stopped",
  "provider_last_error": "insufficient_credit",
  "provider_expires_at": "2026-12-04T10:00:00Z"
}
```

Tao status mapping:

| Tao | Yao |
| --- | --- |
| `pending` | `provisioning` |
| `running` | `online` |
| `stopped` | `suspended` |
| `error` | `error` |
| `deleted` | `released` |

If Tao cannot be queried (provider error/outage), Yao falls back to the
persisted local status and omits the live provider fields. A user-initiated `disconnected` status is not overwritten
by a running Tao instance.

The structured hardware snapshot reported by Tai is included when the node is
online:

```json
{
  "id": "cmp_...",
  "status": "online",
  "hardware": {
    "os": "darwin",
    "arch": "arm64",
    "cpu_cores": 12,
    "memory_mb": 32768,
    "disk_free_mb": 512000,
    "gpus": [],
    "capabilities": ["session"],
    "container_runtimes": [{"name": "docker", "version": "27", "socket": "/var/run/docker.sock"}],
    "tai_version": "2.0.0"
  },
  "ip": "192.168.3.110",
  "networks": [
    {"id": "en0", "name": "en0", "kind": "lan", "family": "ipv4", "address": "192.168.3.110", "prefix_length": 24, "primary": true}
  ],
  "last_seen_at": "2026-11-25T10:00:00Z"
}
```

`gpus` is present as an array when Tai reports GPUs; current Tai builds may
send an empty array. Missing values are omitted rather than filled with fake
zeros. `networks` may include loopback addresses; display the primary
non-loopback address by default. The list endpoint returns the same snapshot
shape as detail.

`PATCH` accepts:

```json
{"name": "New name", "visibility": "team"}
```

### 2.3 Lifecycle

```http
POST /v1/computers/{id}/disconnect
POST /v1/computers/{id}/reconnect
DELETE /v1/computers/{id}
```

- `disconnect` sets status `disconnected`.
  - local: closes the Tai transport; the Computer record and node token remain.
  - cloud: cancels the active provisioning task and waits up to 30 seconds for
    `canceled`; the Tao instance and grants remain. Disconnect never releases a
    cloud instance.
  - a late Tai `offline` event must not overwrite `disconnected`.
- `reconnect` returns a `ReconnectResult`, not a bare Computer.
  - local: the payload contains `node_id`, a rotated `node_token`, `server`, and
    `transport_port`; the host must call `tai.start`.
  - cloud: no `node_token`; Yao restarts Tai on the existing Tao instance and
    returns status `pending`. `already_online=true` means no restart was needed.
  - `computer.provider_type` is the only local/cloud discriminator; do not
    expect a separate `provider` field.
  - calling Reconnect again while the Computer is already `pending` is
    idempotent: it returns `200` with the pending Computer and does **not**
    rotate the node token or start a second Tai process;
  - a `502 cloud_start_failed` during SSH start may still leave the Computer
    `pending` while Yao waits for Tai registration; poll `GET /status` instead
    of immediately retrying Reconnect;
  - if Tai does not register within 30 seconds, Yao sets the Computer to
    `error`;
  - provider errors include `provider` details:
    - `provider_insufficient_credit` (HTTP 402, Tao 402 `insufficient_credit`);
    - `provider_unauthorized`, `provider_not_found`, `provider_rate_limited`,
      `provider_unavailable`;
    - `provider_start_failed`;
    - `cloud_start_failed` remains the fallback for non-provider errors;
  - errors: `409 cloud_task_in_progress`, `409 cloud_instance_released`,
    `502 cloud_start_failed`, `503 cloud_task_cancel_timeout`.
- `DELETE` returns `204`.
  - local: close transport, revoke node token, revoke active grants, delete row.
  - cloud: cancel and wait for the active task (30s), release the Tao instance,
    revoke token/grants, delete the row, and release the task dedupe key.
  - Tao DELETE may return `202` (accepted) or `204`; both count as release
    success.
  - release errors include `provider` details:
    - `provider_release_failed`;
    - `provider_insufficient_credit` when the provider still returns 402;
    - `provider_unavailable` for 5xx;
    - `cloud_release_failed` remains the fallback.
  - on release failure the Computer and grants are retained for retry.
  - cloud task cancellation timeout returns `503 cloud_task_cancel_timeout`;
    show `云电脑正在停止开通，请稍后重试。` and keep Reconnect/Delete available.
  - Delete is the only resource-destroying lifecycle action. Workspaces are not
    archived.

#### ReconnectResult

```json
{
  "computer": {
    "id": "cmp_...",
    "node_id": "node-...",
    "provider_type": "local",
    "status": "pending"
  },
  "computer_id": "cmp_...",
  "node_id": "node-...",
  "node_token": "<new local node token>",
  "server": "https://<yao-host>",
  "transport_port": 6099,
  "expires_at": "...",
  "protocols": ["HTTP/2", "HTTP/3"],
  "already_online": false
}
```

- `node_token` is present only for local Computers; pass it to the host and
  call `tai.start`.
- For cloud Computers the response has no `node_token`; Yao restarts Tai on the
  existing Tao instance.
- `already_online=true` means no restart was performed.
- `computer.provider_type` is the only local/cloud discriminator.

### 2.4 Lease renewal

```http
POST /v1/computers/{id}/renew
Content-Type: application/json

{"duration": "24h"}
```

or:

```json
{"expires_at": "2027-01-01T00:00:00Z"}
```

The current `/renew` handler forwards `lease_source` for an owner; do not expose it in a normal user UI and treat it as administrator-only. If an expired Computer is renewed with `"issue_node_token": true`, the response carries a fresh node token; treat it as a secret. Re-read the Computer via `GET /v1/computers/{id}` for canonical status.

---

## 3. Node-token lifecycle (host agent)

These endpoints are for the host-side Tai agent, not the browser UI.

| Method | Endpoint | Auth | Purpose |
| --- | --- | --- | --- |
| `POST` | `/v1/auth/node-tokens/refresh` | `Authorization: Bearer <node_token>` | rotate/refresh the node token |
| `POST` | `/v1/auth/node-tokens/rotate` | User owner/admin | rotate a Computer's node token (local reconnect also rotates) |
| `DELETE` | `/v1/auth/node-tokens/{jti}` | User owner/admin | revoke a node token by JTI |

Refresh request/response:

```http
POST /v1/auth/node-tokens/refresh
Authorization: Bearer <node-token>
```

```json
{
  "node_token": "<new node token>",
  "expires_at": "2026-11-24T00:00:00Z"
}
```

The old token is invalid after a successful refresh. Store the new token in the host's secure storage.

---

## 4. Status values

| Status | Meaning |
| --- | --- |
| `pending` | waiting for Tai to connect |
| `online` | connected and heartbeating |
| `offline` | lost connection; can normally reconnect |
| `disconnected` | user intentionally disconnected; transport closed, record/token retained, use `/reconnect` |
| `provisioning` | cloud host is being created |
| `expired` | lease expired; node token revoked |
| `released` | deleted/released |

---

## 5. Errors

| Status | Meaning | UI/agent action |
| --- | --- | --- |
| `400` | invalid request, lease duration, or fields | show validation error |
| `401` | missing/invalid user or node token | send user to login, or refresh node token |
| `403` | not owner/admin or forbidden field | hide action / show permissions error |
| `404` | Computer not found | refresh list |
| `501` `not_supported` | current node/SDK cannot provide data | show unavailable state |
| `204` | delete succeeded | remove from list |

---

## 6. Authentication dependency

Computer APIs use the same user session as the rest of Yao:

- Web: HttpOnly cookies from [Web authentication](../auth/web.md).
- Desktop/mobile: OAuth bearer access token from [Desktop](../auth/desktop.md) or [Mobile](../auth/mobile.md).

The host-side Tai agent uses the Computer's `node_token` for node-token endpoints, not the user's access token.

---

## 7. Related documents

- [Computer connections](computer-connections.md) — lifecycle, state flow, and frontend/host responsibilities.
- [Web authentication](../auth/web.md) — browser session.
- [Desktop authentication](../auth/desktop.md) — native desktop OAuth.
- [Mobile authentication](../auth/mobile.md) — iOS/Android OAuth.
- [Authentication API inventory](../auth/api-endpoints.md) — login endpoints.

