# Session API

**Audience:** frontend engineers and coding agents building the Session UI for Yao 2.0.

**Scope:** the Session metadata API, turn history, branches, Session workspace attachments, the ctrl/data WebSockets, and the Realtime audio/render/motion lifecycle. Tai runtime internals are hidden behind Yao.

> **Environment:** see [Environment and API endpoints](../environment.md). All URLs are relative to the operator-provided base URL, for example `https://<your-yao-host>/v1`.

**Related:** [Workspace API](workspace-api.md) · [Computer API inventory](computer-api.md) · [Web authentication](../auth/web.md) · [Desktop authentication](../auth/desktop.md).

**Status:** written against Yao `main` on 2026-12-05 (R-47 Session integration). Requires Tai `9271ce0` and Tai-golang `0c48cbc` or later.

---

## 1. Concepts

A Session has two layers:

```text
Yao Session (persistent)
  id, title, computer, workspace, model/effort, status, turns, messages, branches

Tai runtime Session (live)
  ACP agent process, ctrl stream, data stream, audio/render/motion channels
```

The frontend talks only to Yao. It never connects to a Tai node, never receives a Tai node token, and never sends a provider API key.

### 1.1 Public Session shape

```json
{
  "id": "sess_...",
  "session_id": "sess_...",
  "title": "Fix the upload failure",
  "computer_id": "cmp_...",
  "node_id": "node-...",
  "workspace_id": "ws_...",
  "model": "deepseek-flash",
  "effort": "balanced",
  "lifetime": "stop",
  "approval": "writes",
  "agent": "researcher",
  "status": "running",
  "request_params": {},
  "vault_grants": {},
  "board_id": "",
  "board_column_id": "",
  "last_message_at": "2026-12-05T09:00:00Z",
  "created_at": "2026-12-05T08:59:00Z",
  "updated_at": "2026-12-05T09:00:00Z"
}
```

- `id` and `session_id` are the same public identifier. Use it in every `/sessions/{session_id}` path.
- `node_id` is the resolved Tai node for diagnostics; the frontend does not need to use it.
- `status` is one of `pending`, `queued`, `running`, `waiting`, `completed`, `failed`, `cancelled`, `archived`.
- `last_message_at` is set when a terminal turn is persisted.
- A `session_info_update` data event with a non-empty `title` is written back to the Session title and is visible on the next `GET /sessions/{id}`.

### 1.2 Authorization

Use the normal Yao Bearer token (or the authenticated first-party session cookie). The token/client must include the Session scopes:

```text
chat:sessions:read:all
chat:sessions:write:all
chat:sessions:delete:all

chat:sessions:read:own
chat:sessions:write:own
chat:sessions:delete:own

chat:sessions:read:team
chat:sessions:write:team
chat:sessions:delete:team
```

`own` covers Sessions created by the caller. `team` covers Sessions owned by the current Team. Operators may grant `all` to administrators or desktop clients.

Session attachment uploads also use the Workspace file scopes:

```text
workspace:workspaces:files:all
```

---

## 2. Session lifecycle

```text
POST /sessions
  → pending
  → running
  → completed / failed / cancelled (terminal turn)
  → DELETE
```

### 2.1 Create

```http
POST /v1/sessions
Content-Type: application/json
```

```json
{
  "title": "Fix the upload failure",
  "computer_id": "cmp_...",
  "workspace_id": "ws_...",
  "model": "deepseek-flash",
  "effort": "balanced",
  "lifetime": "stop",
  "approval": "writes",
  "agent": "researcher",
  "vault_grants": {"group_ids": [], "secret_ids": []},
  "board_id": "",
  "column_id": ""
}
```

Validation:

- `computer_id`: required; must be usable by the caller and currently online;
- `workspace_id`: required; must be usable by the caller and provisioned in Tai;
- `model`: when set, Yao resolves the server-side `yao/llm` provider/model and injects the provider matrix into Tai;
- `vault_grants`: public grant references, never secret values;
- `board_id` / `column_id`: optional board projection.

Response: `201 Created`.

```json
{"session": {"id": "sess_...", "status": "running", "...": "..."}}
```

Yao creates the Session's Workspace branch (`branch = session_id`) and opens the Tai runtime before returning. If the Computer/Workspace/runtime is unavailable, the request fails and the Session is not reported as running.

### 2.2 List

```http
GET /v1/sessions?computer_id=cmp_...&status=running&page=1&page_size=20
```

Response:

```json
{
  "data": [{"id": "sess_...", "title": "Fix the upload failure", "status": "running"}],
  "total": 1,
  "page": 1,
  "page_size": 20
}
```

Only Sessions visible to the caller are returned. The list is Yao's persistent list, not a live Tai memory table.

### 2.3 Get / update / delete

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/v1/sessions/{session_id}` | get one Session |
| `PATCH` | `/v1/sessions/{session_id}` | update title/board/request parameters/vault metadata |
| `DELETE` | `/v1/sessions/{session_id}` | close Tai runtime and delete Session metadata |

`PATCH` accepts:

```json
{
  "title": "New title",
  "model": "deepseek-flash",
  "effort": "balanced",
  "lifetime": "stop",
  "approval": "writes",
  "agent": "researcher",
  "board_id": "board_...",
  "column_id": "col_...",
  "request_params": {},
  "vault_grants": {},
  "metadata": {}
}
```

Runtime-setting semantics:

- `model` / `effort`: on a running Session, Yao rebuilds the LLM matrix and applies it through Tai `update_session`; otherwise it is persisted for the next open/resume.
- `lifetime` / `approval` / `agent`: only mutable while the Session is idle. A running Session returns `409 session_conflict` for these fields; Tai has no safe live update for them.
- All values are reflected by the next `GET /v1/sessions/{id}`.

`DELETE` returns `204 No Content`.

### 2.4 Resume

```http
POST /v1/sessions/{session_id}/resume
```

Reopens the Tai runtime after a disconnect. A Session with `status=running` is resumable only when its runtime metadata reports `disconnected` or `recovery_gap`; otherwise the request returns `409 session_conflict`.

---

## 3. Turn and message history

Turns are persisted only when the turn reaches a terminal state (`completed`, `failed`, `cancelled`). While a turn is running, its events are held in memory and streamed over the data WebSocket. Yao writes the full terminal turn before emitting the `idle` state to the client, so a client that observes idle can immediately read history.

### 3.1 List turns

```http
GET /v1/sessions/{session_id}/turns?limit=20&cursor=<turn_id>&include=running
```

```json
{
  "data": [
    {
      "turn_id": "sess_...",
      "session_id": "sess_...",
      "turn_index": 0,
      "status": "completed",
      "input": {"message": "hello"},
      "output": {"messageId": "m1", "content": [{"type": "text", "text": "hello"}]},
      "usage": {},
      "events": [],
      "started_at": "2026-12-05T09:00:00Z",
      "ended_at": "2026-12-05T09:00:02Z"
    }
  ],
  "total": 1
}
```

- Turns are ordered newest-first.
- `cursor` skips turns until the given `turn_id` is reached.
- `include=running` prepends the in-memory running turn (status `running`, partial events). It is not crash-durable; only terminal turns are persisted.
- `events` contains normalized ACP events for replay.

### 3.2 Get one turn

```http
GET /v1/sessions/{session_id}/turns/{turn_id}
```

### 3.3 Messages projection

```http
GET /v1/sessions/{session_id}/messages?limit=50&before=<message_id>
```

Messages are projected from terminal turn events. `agent_message_chunk` and `user_message_chunk` are merged by `messageId` into final text.

```json
{
  "data": [
    {
      "turn_id": "sess_...",
      "messageId": "m1",
      "kind": "agent_message",
      "message_id": "m1",
      "text": "hello"
    }
  ],
  "has_more": true,
  "next_before": "sess_...",
  "last_seq": 123
}
```

`before` is currently a turn cursor, not a message cursor; use turn pagination for strict history ordering.

---

## 4. Branches

Session branch APIs operate on the Session's Workspace.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/v1/sessions/{session_id}/branches` | list Workspace branches |
| `POST` | `/v1/sessions/{session_id}/branches` | create a branch |
| `GET` | `/v1/sessions/{session_id}/branches/{name}` | branch detail |
| `DELETE` | `/v1/sessions/{session_id}/branches/{name}` | delete a branch |

```json
{"name": "feature", "from": "sess_..."}
```

- `from` defaults to the Session branch (`session_id`).
- Creating or deleting the `session_id` branch or `main` is rejected.
- Anchor-based history truncation is not supported in this version.

Response for list:

```json
{"data": [{"name": "sess_...", "head": "..."}]}
```

---

## 5. Attachments

Attachments live on the Session's Workspace branch:

```text
<session branch>/.attachments/<file>
```

Upload with the Workspace Dropzone endpoint:

```http
POST /v1/workspaces/{workspace_id}/files/upload?branch={session_id}&path=.attachments/name.pdf
```

The upload contract is the same as [Workspace API § Dropzone](workspace-api.md): `dzuuid`, chunking, and a final `sha256` field. Files under `.attachments/` are not included in message history.

---

## 6. ctrl WebSocket

```text
WS /v1/sessions/{session_id}/ctrl
```

The connection uses the same authentication as the REST API. Only one ctrl reader is allowed per Session; a second connection is rejected with `409 session_conflict`.

### 6.1 Frames

Client → Yao:

```json
{"kind": "prompt", "data": {"message": "hello"}}
```

Yao → client:

```json
{"kind": "action.accepted", "data": {"turn_id": "sess_..."}}
```

Supported client kinds:

| kind | data | Purpose |
|---|---|---|
| `prompt` | `{message, id?, content?, attachments?}` | start a new turn |
| `followup` | `{message}` | queue/follow up during a turn |
| `steer` | `{message}` | steer a running turn |
| `cancel` | — | cancel the current turn |
| `close` | — | close the Tai runtime |
| `read` | `{limit, before?}` | read message history over ctrl |
| `resolve_permission` | `{request_id, response}` | answer a permission request |
| `resolve_elicitation` | `{id, response}` | answer a structured input request |
| `update_queue` | `{action, messageId?, content?}` | edit the steer/follow-up queue |
| `update_session` | `{model?, effort?, lifetime?, approval?, agent?, ...}` | apply safe live Session settings |
| `set_config_option` | `{configId, value: {type, value}}` | forward an ACP config option |
| `start_realtime` | `{providers, audio?, motion?, video?}` | start Realtime |
| `stop_realtime` | — | stop Realtime |
| `update_realtime` | `{audio?, motion?, video?}` | update Realtime configuration |
| `audio_commit` / `audio_clear` / `audio_interrupt` | — | audio control |
| `response_create` | — | create a Realtime response |

Yao may also forward Tai action events on ctrl, including:

- `realtime.started`
- `realtime.updated`
- `realtime.stopped`
- `realtime.error`
- permission/elicitation action events
- `error` frames for invalid requests

`read` returns:

```json
{"kind": "read_complete", "data": {"messages": [], "has_more": true, "next_before": "turn_...", "last_seq": 123}}
```

### 6.2 Realtime start payload

```json
{
  "kind": "start_realtime",
  "data": {
    "providers": {
      "primary": {"provider_id": "openai", "model": "gpt-realtime-mini"}
    },
    "audio": {
      "input_format": "pcm16",
      "output_format": "pcm16",
      "sample_rate": 24000,
      "channels": 1,
      "voice": "alloy"
    },
    "motion": {
      "enabled": true,
      "provider": "fast",
      "profile": "arkit_52",
      "fps": 30
    }
  }
}
```

The frontend only sends `provider_id`/`model`. Yao resolves the provider from `yao/llm`, injects `base_url`/`api_key`/`api` server-side, and never returns the key. Yao waits for Tai `realtime.started` before reporting success; on failure it returns `realtime.error`.

Realtime records are stored in `session_realtime` (status, capabilities, node, channel metadata), `session_realtime_snapshots` (initial/final transcript/emotion snapshots), and `session_realtime_tasks` (task cards). API keys are stripped before persistence.

`realtime.started` carries the real Tai payload:

```json
{
  "kind": "realtime.started",
  "data": {
    "capabilities": {"audio": true, "motion": true},
    "audio_channel_id": 1,
    "motion_channel_id": 2
  }
}
```

Realtime task cards:

```http
GET /v1/sessions/{session_id}/realtime/tasks
```

```json
{"data": [{"task_id": "task_...", "status": "complete", "instruction": "..."}]}
```

`realtime.task_start` / `realtime.task_end` / `realtime.task_cancel` are persisted; `motion_channel_id=0` means Tai disabled motion.

---

## 7. data WebSocket

```text
WS /v1/sessions/{session_id}/data
```

Frames are normalized ACP events:

```json
{"seq": 12, "kind": "agent_message_chunk", "data": {"messageId": "m1", "content": {"type": "text", "text": "hi"}}}
```

Important kinds:

- `agent_message_chunk` / `user_message_chunk` / `agent_thought_chunk`
- `tool_call_update`
- `state_update` — terminal `idle` carries `stopReason`
- `requires_action` — the Session is waiting for permission/input
- `notice`

Only one data reader is allowed per Session. Yao persists the current turn's events in memory and writes the terminal Turn before forwarding the terminal `state_update`.

### 7.1 Status mapping

```text
idle + end_turn              → completed
idle + cancelled             → cancelled
idle + error                 → failed
requires_action              → waiting
```

---

## 8. Realtime media WebSockets

After `realtime.started`, the client may connect:

```text
WS /v1/sessions/{session_id}/audio
WS /v1/sessions/{session_id}/render
WS /v1/sessions/{session_id}/motion
```

- `audio`: binary PCM16 frames in both directions.
- `render`: JSON events such as `transcript.delta`, `transcript.done`, `emotion`, `audio.done`.
- `motion`: JSON motion/blendshape frames.

Yao proxies these channels to Tai. Audio is not persisted; transcript/emotion segments are written to `session_realtime_snapshots` by the Session Realtime lifecycle.

A third-party realtime provider can be unavailable independently of the Session; treat `realtime.error` as recoverable and keep the text Session open.

---

## 8.1 Global Session events

`GET /v1/events` now includes:

```json
{"type": "session.status", "data": {"sessionId": "sess_...", "status": "running"}}
{"type": "session.closed", "data": {"sessionId": "sess_..."}}
```

Access is limited to the Session owner, the current Team, or a token carrying `chat:sessions:read:all`.

## 9. Errors

Errors use the normal OpenAPI error shape:

```json
{"error": "session_forbidden", "error_description": "access denied"}
```

| HTTP | code | Meaning |
|---|---|---|
| 400 | `invalid_request` | malformed input |
| 401 | `auth_required` | missing/expired authentication |
| 403 | `session_forbidden` | caller cannot access the Session |
| 404 | `session_not_found` | not found or already deleted |
| 409 | `session_conflict` | turn already running, wrong resume state, or single-reader conflict |
| 422 | `invalid_request` | validation failure |
| 502 | `runtime_unavailable` | Tai runtime/Computer/Tai node unavailable |
| 504 | `runtime_timeout` | Tai timeout |

---

## 10. Minimal frontend flow

```text
1. POST /v1/sessions
2. open /ctrl and /data WebSockets
3. send {"kind":"prompt","data":{"message":"..."}}
4. render data events; wait for state_update idle
5. GET /v1/sessions/{id}/turns to load durable history
6. for voice: start_realtime → wait realtime.started → connect audio/render/motion
7. stop_realtime → wait realtime.stopped
8. DELETE /v1/sessions/{id}
```

### 10.1 Reconnect

On ctrl/data disconnect:

1. reconnect both WebSockets;
2. call `POST /v1/sessions/{id}/resume` when the Session is resumable;
3. reload terminal history from `/turns`;
4. do not assume in-flight events were persisted; only terminal turns are durable.

---

## 11. Verification

The repository E2E suite covers:

- Session create/list/get/delete;
- ctrl prompt and `action.accepted`;
- data events through `state_update idle`;
- terminal Turn persistence and `/turns` query;
- branch and `.attachments` file;
- OpenAI Realtime start/stop and `session_realtime`/snapshot persistence (when the realtime provider is configured);
- no-key fallback (Session opens, prompt skipped).

See `openapi/sessions/sessions_e2e_test.go` in the repository.
