# Cloud Products, Async Purchase, and Purchase Snapshot

**Audience:** CUI cloud computer flows and host/integration engineers.

## 1. Live products

```http
GET /v1/products?source=tao&policy=paid&status=enabled
```

`/v1/products` is a source-neutral API: `source` selects a registered product
provider. Tao is the first provider (`source=tao`); future sources can register
without changing the endpoint or response model. Yao proxies the selected
provider on each request; it does **not** read or write `__yao.products`.

The endpoint requires the token scope:

```text
product:products:read
```

Unknown/missing `source` is `400`; provider failures are surfaced as `5xx`
(or the provider's auth error) without falling back to another source.

Each item includes:

```json
{
  "id": "tao-...",
  "name": "cvm-2c2g",
  "scope": "system",
  "source": "tao",
  "region": "gz-cn",
  "resource": "cvm-2c2g",
  "spec": {"cpu_cores": 2, "memory_mb": 2048, "disk_gb": 50, "bandwidth_mbps": 1, "images": ["tao-base-1.0"]},
  "policy": "paid",
  "total_slots": 100,
  "available_slots": 100,
  "billing_units": ["HOUR", "MONTH"],
  "prices": {"HOUR": 480, "MONTH": 286800},
  "duration_tiers": [{"months": "1-2", "discount": 0.87}],
  "images": ["tao-base-1.0"],
  "health": "healthy",
  "status": "enabled"
}
```

The live Tao `id` includes `region`; do not mix it with the legacy sync
product id (`service + resource` only). Unknown sources return `400`; a
provider failure is reported as `5xx` without falling back to another source.

## 2. Purchase + provisioning task

```http
POST /v1/tao/computers
Authorization: <Yao session>
```

```json
{
  "resource": "cvm-2c2g",
  "region": "gz-cn",
  "name": "Linux build host",
  "billing_unit": "HOUR",
  "request_params": {"image": "tao-base-1.0"},
  "members": [],
  "computer": {"name": "My cloud computer", "visibility": "private"}
}
```

Response: `202 Accepted`

```json
{"task_id": "task_...", "status": "queued"}
```

The server enqueues a durable task; it performs purchase → Tao instance →
bootstrap → `tai start` in the background. CUI must not call the legacy
`GET /v1/tao/computers/{instance_id}` for provisioning.

Status:

```http
GET /v1/tao/computers/tasks/{task_id}
```

```json
{
  "task_id": "task_...",
  "status": "queued | running | succeeded | failed | canceled",
  "phase": "purchase | provision | tai | ready",
  "instance_id": "inst_...",
  "computer_id": "cmp_...",
  "error": null,
  "error_code": null
}
```

A failed task is HTTP `200` with `status=failed` and the real `error`
message. `instance_id` can be present on a failed task when failure happened
after Tao created the instance; do not retry that purchase while the Computer
still exists.

A canceled task is HTTP `200` with `status=canceled` and
`error_code=computer_disconnected`; it is a user-driven terminal state, not a
provisioning failure. If the Computer was deleted, a later duplicate purchase
may create a fresh task.

## 3. Server-side dedupe

CUI never sends `Idempotency-Key`. Yao computes a dedupe key from:

```text
user_id, team_id, resource, region, image, disk_gb,
billing_unit, period_months, computer.name, visibility, members
```

- queued/running duplicate returns the existing task (`202`);
- succeeded task with an existing Computer returns the existing task (`202`);
- failed/canceled/succeeded task whose Computer has been deleted:
  - the old task is retained for audit;
  - its `dedupe_key` is archived as `closed:<task_id>`;
  - a fresh task is created for the new purchase;
- failed/canceled task with an existing Computer returns `409 purchase_conflict`;
- a failed task with an instance but no Computer returns `409 purchase_conflict`
  until that state is reconciled;
- deleting the Computer releases the dedupe key for a future purchase.

CUI should treat `409 purchase_conflict` as terminal only while the old
Computer/instance is still present; after Delete, a new purchase is allowed.

## 4. Purchase snapshot

`GET /v1/computers/{id}` includes the immutable facts captured when Tao
created the instance:

```json
{
  "purchase": {
    "resource": "cvm-2c2g",
    "region": "gz-cn",
    "image": "tao-base-1.0",
    "billing_unit": "HOUR",
    "period_months": null,
    "price_credits": 1,
    "price_total_credits": null,
    "expires_at": null,
    "purchased_at": "2026-11-26T10:00:00Z"
  }
}
```

`purchase` is omitted for Computers purchased before this feature or for
non-purchase computers. It never depends on the current Tao catalog; a
delisted product remains visible on the purchased Computer.

## 5. Events

The worker advances Computer status through the normal Computer service, so
`computer.created`, `computer.status`, and the lifecycle events
`computer.pending/online/disconnected/released` invalidate list/detail.
After a WebSocket disconnect, use `GET /v1/computers/{id}/status` as a
low-frequency fallback.

## 6. Provider errors

Cloud Reconnect/Delete preserve the Tao provider diagnostic:

```json
{
  "error": "provider_insufficient_credit",
  "error_description": "cloud provider rejected the operation: insufficient balance",
  "provider": {
    "status": 402,
    "code": "insufficient_credit",
    "message": "insufficient balance"
  },
  "instance_id": "inst_...",
  "task_id": "task_..."
}
```

Stable codes:

```text
provider_insufficient_credit
provider_unauthorized
provider_not_found
provider_rate_limited
provider_unavailable
provider_start_failed
provider_release_failed
```

- `provider.message` is for diagnostics; CUI must not render it directly.
- Release errors always use `provider_release_failed` and keep the Computer
  record for retry.
- `cloud_start_failed` / `cloud_release_failed` are fallbacks for non-provider
  failures.
- Tao DELETE `202`/`204` both mean release accepted/succeeded.

## 7. Disconnect and Delete

```http
POST /v1/computers/{id}/disconnect
```

- keeps the Tao instance and Computer record;
- cancels the active provisioning task and waits up to 30 seconds for `canceled`;
- status remains `disconnected`; a later `offline` node event must not overwrite it;
- CUI should show Reconnect after Disconnect;
- if a rare cancellation timeout returns `503 cloud_task_cancel_timeout`, show
  `云电脑正在停止开通，请稍后重试。`, keep the card and Reconnect/Delete actions,
  and retry Disconnect; do not show a generic action error.

```http
DELETE /v1/computers/{id}
```

- cancels/waits for the active task;
- releases the Tao instance;
- revokes token and active grants;
- deletes the Computer;
- archives the task dedupe key;
- returns `204`.

Delete is the only action that destroys the cloud instance.

Cloud Reconnect is idempotent while the Computer is `pending`: a retry returns
the pending Computer without rotating the node token or starting a second Tai
process. If the SSH start command reports `502 cloud_start_failed` after the
remote process may already have started, keep polling status until `online` or
until the 30-second registration timeout marks it `error`.
