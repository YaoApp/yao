# Workspace API

**Audience:** frontend engineers and coding agents building the Workspace UI for Yao 2.0.

**Scope:** the Workspace metadata API, branch API, file API, chunked upload, grants, and the administrative health/reconcile endpoint. Tai worker/transport details are hidden behind Yao.

> **Environment:** see [Environment and API endpoints](../environment.md). All URLs are relative to the operator-provided base URL, for example `https://<your-yao-host>/v1`.

**Related:** [Computer API inventory](computer-api.md) · [Computer connections](computer-connections.md) · [Session API](session-api.md) · [Web authentication](../auth/web.md) · [Desktop authentication](../auth/desktop.md).

**Status:** written against Yao `main` on 2026-12-02. Requires Tai `85ac07e` or later.

---

## 1. Concepts

A Workspace has two layers:

```text
Yao workspaces metadata
  id, name, description, scope, visibility, computer_id, status, ordering

Tai runtime workspace
  files, branches, commits, merge, history
```

The frontend talks only to Yao. It never needs a Tai `nodeId` or a Tai app cookie.

### 1.1 Public Workspace shape

```json
{
  "id": "ws_...",
  "name": "Project",
  "description": "",
  "scope": "user",
  "visibility": "private",
  "computer_id": "cmp_...",
  "status": "active",
  "position": 0,
  "pinned": false,
  "listed": true,
  "metadata": {},
  "created_at": "2026-12-02T03:00:00Z",
  "updated_at": "2026-12-02T03:00:00Z"
}
```

- `remote_id` is internal and never returned.
- `metadata` keys starting with `_` are internal and never returned.
- `status` is one of `provisioning`, `active`, `suspended`, `archived`.
- `scope` is `user` or `team`.
- `visibility` is `private` or `shared`; grants still determine access.

### 1.2 Authorization

Use the normal Yao Bearer token. The token/client must include the Workspace scopes:

```text
workspace:workspaces:read:all
workspace:workspaces:write:all
workspace:workspaces:delete:all
workspace:workspaces:files:all
share:shares:write:all
```

Computer calls continue to use the Computer scopes, including:

```text
computer:computers:read:all
```

Check with the operator's OAuth client configuration; a valid token without the required scope receives `403`.

---

## 2. Workspace CRUD

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/v1/workspaces` | list Workspaces |
| `POST` | `/v1/workspaces` | create a Workspace |
| `GET` | `/v1/workspaces/{id}` | get one Workspace |
| `PATCH` | `/v1/workspaces/{id}` | update name/description/visibility/order |
| `DELETE` | `/v1/workspaces/{id}` | delete the Workspace and runtime files |

### 2.1 List

```http
GET /v1/workspaces?computer_id=cmp_...&scope=user&status=active&page=1&page_size=20
```

Query parameters:

| Name | Description |
|---|---|
| `computer_id` | filter by bound Computer |
| `scope` | `user` / `team` |
| `status` | `provisioning` / `active` / `suspended` / `archived` |
| `listed` | `true` / `false` (default: only `true`) |
| `page` | default `1` |
| `page_size` | default `20`, max `200` |

Response:

```json
{
  "data": [{"id": "ws_...", "name": "Project"}],
  "page": 1,
  "page_size": 20,
  "total": 1
}
```

Only Workspaces owned by the caller or shared by an active `read`/`use` grant are returned. A system administrator may see all Workspaces.

### 2.2 Create

```http
POST /v1/workspaces
Content-Type: application/json
Idempotency-Key: optional-client-key
```

```json
{
  "name": "Project",
  "description": "Team project",
  "scope": "user",
  "visibility": "private",
  "computer_id": "cmp_...",
  "metadata": {}
}
```

Validation:

- `name`: required, 1–128 characters;
- `computer_id`: required and must be usable by the caller;
- `scope=team`: the current token/AuthorizedInfo must provide the team;
- `metadata`: public extension keys only; keys starting with `_` are stripped from public responses.

Response:

```text
201 Created   new Workspace
200 OK        idempotent replay of the same key + request
```

The create path is asynchronous only internally; the HTTP response is returned after the Tai runtime workspace is created. If the Computer is offline, the API returns an error and does not report success.

`Idempotency-Key` is optional but recommended. Reusing the key with a different normalized request returns `409 workspace_conflict`.

### 2.3 Update

```http
PATCH /v1/workspaces/{id}
```

```json
{
  "name": "New name",
  "description": "Updated",
  "visibility": "shared",
  "position": 2,
  "pinned": true,
  "listed": true,
  "metadata": {}
}
```

All fields are optional. `name` is also applied to the Tai runtime workspace; the runtime workspace ID remains unchanged.

`scope` and `computer_id` cannot be changed after creation.

### 2.4 Delete

```http
DELETE /v1/workspaces/{id}
```

```text
204 No Content
```

The runtime workspace is deleted before Yao metadata and grants. If runtime deletion fails, the Workspace is kept so the operation can be retried. If grant revocation fails, metadata is also kept rather than leaving orphaned access.

---

## 3. Computer-scoped query

This is a separate Computer-domain convenience endpoint. It performs a live Tai runtime listing, not a Yao metadata query:

```http
GET /v1/computers/{computer_id}/workspaces
```

Response:

```json
[{"id": "ws_...", "name": "Project"}]
```

Use it when the UI needs the node's current runtime view (including runtime workspaces not yet managed by Yao). For normal Workspace pages use:

```http
GET /v1/workspaces?computer_id=cmp_...
```

The general endpoint returns paginated Yao metadata and does not require the node to be online. The Computer-scoped endpoint requires Computer `read`/`use` permission.

---

## 4. Branches

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/v1/workspaces/{id}/branches` | `BranchInfo[]` |
| `POST` | `/v1/workspaces/{id}/branches` | create a branch |
| `DELETE` | `/v1/workspaces/{id}/branches/{name}` | delete a branch |
| `POST` | `/v1/workspaces/{id}/branches/{name}/commit` | commit |
| `POST` | `/v1/workspaces/{id}/branches/{name}/rollback` | rollback |
| `POST` | `/v1/workspaces/{id}/merge` | merge |
| `GET` | `/v1/workspaces/{id}/branches/{branch}/log` | branch log |
| `GET` | `/v1/workspaces/{id}/history` | workspace history |
| `GET` | `/v1/workspaces/{id}/commits/{commit_id}` | commit detail |

### 4.1 Shapes

```json
{"name": "main", "head": "commit-id", "meta": {}}
```

```json
{"id": "commit-id", "parent": "commit-id", "message": "message", "time": 1796000000}
```

`time` is Unix seconds.

Create:

```json
{"name": "feature", "from": "main", "meta": {}}
```

Commit:

```json
{"message": "add file"}
```

Rollback:

```json
{"commit_id": "commit-id"}
```

Merge:

```json
{"from": "feature", "into": "main", "delete_source": false, "message": "merge feature"}
```

Merge conflicts are returned in the normal `200` result:

```json
{"commit_id": "...", "conflicts": ["path"]}
```

### 4.2 Main and session branches

- `main` is reserved:
  - `POST /branches` with `name=main` → `409 branch_conflict`;
  - `DELETE /branches/main` → `409 branch_conflict`.
- A session branch name is the session ID. The API checks active sessions before deleting a branch or merging with `delete_source=true`.
- Active session deletion returns:

```text
409 session_branch_active
```

The frontend should not expose a delete action for active session branches; the backend still enforces it.

---

## 5. Files

All file endpoints use a `branch` query parameter, default `main`. The branch is a file-operation context, not part of the path.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/v1/workspaces/{id}/files?branch=main&path=src` | stat/list directory |
| `GET` | `/v1/workspaces/{id}/files/content?branch=main&path=src/a.go` | stream file content |
| `PUT` | `/v1/workspaces/{id}/files/content?branch=main&path=src/a.go` | write file |
| `DELETE` | `/v1/workspaces/{id}/files?branch=main&path=src/a.go&recursive=false` | delete file/directory |
| `POST` | `/v1/workspaces/{id}/files/mkdir?branch=main` | create directory |
| `POST` | `/v1/workspaces/{id}/files/rename?branch=main` | rename/move |
| `GET` | `/v1/workspaces/{id}/files/preview?branch=main&path=src/a.go` | preview/stream |

`PUT`, `DELETE`, `mkdir`, and `rename` return `204 No Content` on success.

### 5.1 FileStat

```json
{
  "isDir": true,
  "path": "src",
  "name": "src",
  "entries": [
    {"name": "a.go", "isDir": false, "size": 120, "modTime": 1796000000}
  ]
}
```

- `size` is bytes;
- `modTime` is Unix seconds;
- entries are returned only for directories.

### 5.2 Content and preview

- `GET content` returns the raw file stream and supports HTTP `Range`;
- `GET preview` uses the same stream and is intended for preview/Range clients;
- `PUT content` sends the raw request body; do not wrap it in multipart;
- `path` is relative to the branch root; `..` and absolute paths are rejected;
- a directory passed to `content` returns `422`.

### 5.3 Mkdir / rename / delete

```json
{"path": "src/components"}
```

```json
{"from": "src/a.go", "to": "src/b.go"}
```

Delete a directory recursively:

```text
DELETE ...?path=src&recursive=true
```

---

## 6. Dropzone chunked upload

Large files use a Dropzone-compatible multipart chunk protocol. Chunks may
arrive out of order and are streamed directly to Tai; Yao does not buffer the
complete file.

```http
POST /v1/workspaces/{id}/files/upload?branch=main&path=big.zip
Content-Type: multipart/form-data; boundary=...
Content-Range: bytes 0-8388607/104857600
```

Multipart fields:

| Field | Meaning |
|---|---|
| `file` | chunk bytes |
| `dzuuid` | client-generated upload UUID |
| `dzchunkindex` | zero-based chunk index |
| `dztotalfilesize` | complete file size in bytes |
| `dzchunksize` | chunk size |
| `dztotalchunkcount` | total number of chunks |
| `dzchunkbyteoffset` | byte offset of this chunk |
| `sha256` | lowercase SHA-256 of the complete file; required on the final chunk |

Response while uploading:

```json
{
  "dzuuid": "8b1c...",
  "dzchunkindex": 2,
  "received": 25165824,
  "total": 104857600,
  "status": "uploading"
}
```

Response after the final chunk is committed:

```json
{
  "dzuuid": "8b1c...",
  "status": "completed",
  "path": "big.zip",
  "size": 104857600
}
```

Rules:

- `dzchunksize` and the actual `file` size must each be at most 16 MiB;
- total file size must be at most 4 GiB;
- `Content-Range` must match `dzchunkbyteoffset` and the chunk bytes;
- the same `dzuuid + dzchunkindex` is idempotent while the upload is active;
- conflicting metadata or chunk content returns `409`;
- chunk state expires after 15 minutes of inactivity;
- incomplete uploads are never visible in Files;
- the target file is replaced only after all chunks and the SHA-256 validate;
- use `multipart/form-data`; `file` is the default Dropzone file field name.

CUI computes progress locally from completed chunks plus the current XHR
`upload.onprogress`; no server progress endpoint is required. Cancel only
stops sending remaining chunks; the server aborts/cleans unfinished state.

Error statuses:

| HTTP | Code |
|---|---|
| `400` | `invalid_request` — malformed Dropzone fields / Content-Range / chunk >16 MiB |
| `403` | `workspace_forbidden` |
| `404` | `upload_not_found` |
| `409` | `upload_conflict` / `upload_completed` |
| `413` | `upload_too_large` |
| `422` | `upload_incomplete` / `upload_invalid` |

---

## 7. Grants

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/v1/workspaces/{id}/grants` | active Workspace grants |
| `DELETE` | `/v1/workspaces/{id}/grants/{grant_id}` | revoke a grant |

Requires `manage` permission on the Workspace. `GET` returns the standard
`Page` envelope:

```json
{"data": [Grant], "page": 1, "page_size": 20, "total": 1}
```

Grant fields:

```json
{
  "id": "grant-...",
  "resource_type": "workspace",
  "resource_id": "ws_...",
  "subject_type": "user",
  "subject_id": "user-...",
  "permissions": ["read", "write"],
  "status": "active",
  "expires_at": "2026-12-03T00:00:00Z",
  "created_at": "2026-12-02T03:00:00Z"
}
```

Creating grants is handled by the generic approval/grant flow; this API lists and revokes existing grants. Team / Specified sharing must use `POST /v1/approvals` with `target_type=workspace`; see [Workspace sharing approvals](#13-team-and-specified-sharing-via-approval-r-43).

---

## 8. Administrative health / reconcile

```http
POST /v1/workspaces/reconcile
```

Requires a system administrator. Optional body:

```json
{"computer_id": "cmp_..."}
```

Without `computer_id`, all Computers with Workspace metadata are checked.

Response:

```json
{
  "checked": 10,
  "active": 8,
  "suspended": 1,
  "attached": 1,
  "remote_missing": ["ws_..."],
  "unknown": ["ws_..."],
  "errors": []
}
```

The same check runs in a background worker every 5 minutes. It repairs metadata only:

- Yao has, Tai missing → `suspended`;
- unknown remote ID with unique owner+name → attach remote ID;
- never auto-creates or auto-claims a runtime workspace.

---

## 9. Errors

Error body format:

```json
{"error": "workspace_forbidden", "error_description": "..."}
```

Common statuses/codes:

```text
401  unauthenticated / unauthorized
403  forbidden / workspace_forbidden
404  workspace_not_found / workspace_runtime_missing / not_found / file_not_found
409  branch_conflict / session_branch_active / workspace_conflict
413  upload_too_large
422  invalid_request
500  server_error
501  not_supported
503  tai_unavailable
```

`Workspace` creation replay returns `200`; a newly created Workspace returns `201`.

---

## 10. Frontend integration notes

1. **Use `/v1/workspaces`** for the Workspace page. Do not use the Computer-scoped endpoint as a replacement; it is a node-live view.
2. **Never send `remote_id`**; it is not part of the public contract.
3. **Computer permission is required in addition to Workspace permission.** A Workspace grant alone is not enough if the caller cannot use/view the bound Computer.
4. **Branch deletion** must respect `409 session_branch_active`; hide active session branch delete actions.
5. **Computer deletion deletes its Workspaces.** Show a confirmation with the Workspace count before deleting a Computer. The count can be read from:

```http
GET /v1/workspaces?computer_id=cmp_...&page=1&page_size=1
```

6. **File APIs use `branch` query**, not `branch` path segments.
7. **Large files:** use Dropzone multipart chunks with one `dzuuid` per file; chunks may arrive out of order and the final chunk must include `sha256`.
8. **CUI display:** `main` should normally be the default branch; session branches should be grouped/labeled by the session ID. Branch display policy is a frontend concern; deletion protection is backend-enforced.

---

## 11. Minimal flow

```text
GET  /v1/workspaces?computer_id=cmp_...
POST /v1/workspaces                  (select Computer)
GET  /v1/workspaces/{id}
GET  /v1/workspaces/{id}/branches
GET  /v1/workspaces/{id}/files?branch=main&path=
PUT  /v1/workspaces/{id}/files/content?branch=main&path=...
POST /v1/workspaces/{id}/files/upload
POST /v1/workspaces/{id}/branches
POST /v1/workspaces/{id}/branches/{name}/commit
POST /v1/workspaces/{id}/merge
DELETE /v1/workspaces/{id}
```


---

## 12. Identity, members, and share links (R-41)

Workspace list/get/create/update responses now include caller-specific fields:

```json
{
  "owner": "user_...",
  "current_user_role": "owner",
  "permissions": ["read", "use", "write", "delete", "manage", "share"],
  "__i18n": {
    "zh-CN": {"name": "研究笔记", "description": "..."},
    "en-US": {"name": "Research Notes", "description": "..."}
  }
}
```

- `owner` is the Workspace creator user ID;
- `current_user_role` is `owner | admin | editor | viewer`;
- `permissions` is the effective permission set;
- Admin/Editor receive `share` by default; Viewer does not;
- `__i18n` is omitted when unset or empty;
- `remote_id` and `_`-prefixed metadata remain private.

### 12.1 Members

```http
GET /v1/workspaces/{id}/members
```

Requires Workspace `read/use` and Computer access. Returns `{"data":[...]}` with owner and active grants, including `subject_type=user` and `subject_type=team` rows. The owner row has `source=owner`.

### 12.2 Workspace file share

```http
POST /v1/workspaces/{id}/files/share?branch=main
Content-Type: application/json
Idempotency-Key: optional

{"path": "reports/smoke-test.md", "expires_in_days": 7}
```

```json
{
  "id": "shr_...",
  "url": "https://<yao-host>/v1/shares/<token>/content",
  "expires_at": "2026-12-10T00:00:00Z"
}
```

- Only regular files; directories return `422`;
- `expires_in_days` accepts `1 | 7 | 30`; default `7`;
- requires Workspace `read/use` + `share` and Computer use;
- the share is a copy; later source changes do not affect the link;
- the link is public and does not require OAuth.

### 12.3 Generic shares

```http
POST /v1/shares
GET  /v1/shares/{token}
GET  /v1/shares/{token}/content
DELETE /v1/shares/{id}
```

Generic create body:

```json
{
  "resource_type": "workspace_file",
  "resource_id": "ws_...",
  "resource_ref": "main:reports/smoke-test.md",
  "expires_in_days": 7
}
```

- `POST`/`DELETE` require `share:shares:write:all`;
- the provider still enforces the resource permission;
- `GET /v1/shares/{token}` returns metadata;
- `GET /v1/shares/{token}/content` streams the file;
- revoked or expired links return `404`;
- `Idempotency-Key` replays the same share/URL;
- same key with a different request returns `409 share_conflict`;
- a retry while the share is still `creating` returns `409 share_pending`;
- revoke returns `204` and is idempotent.

### 12.4 CUI checklist

- Use `permissions` to enable/disable share actions; do not infer from role alone.
- Render `subject_type=team` member rows.
- Persist `share.id` to offer revoke.
- Treat `share_pending` as retryable, not as a successful link.
- Team / Specified sharing is approval-based; see §13.


## 13. Team and Specified sharing via approval (R-43)

R-41 covers public file links. R-43 covers Workspace membership sharing:
Team and Specified sharing are approval requests, not direct grant writes.

```http
POST /v1/approvals
```

```json
{
  "target_type": "workspace",
  "target_id": "ws_...",
  "request_type": "share",
  "action": "grant",
  "payload": {
    "visibility": "members",
    "members": [
      {"subject_type": "user", "subject_id": "user_...", "role": "editor"},
      {"subject_type": "user", "subject_id": "user_...", "role": "viewer"}
    ],
    "reason": "project collaboration"
  }
}
```

Team sharing uses:

```json
{"visibility": "team"}
```

### 13.1 Payload rules

- `visibility` is `team` or `members`;
- `members[]` requires `subject_type=user`, `subject_id`, and one of
  `viewer | editor | admin`;
- members must be active members of the Workspace team;
- the requester cannot be listed as a member;
- `visibility=team` requires a Workspace `team_id`; a user-scoped Workspace
  with a `team_id` is allowed;
- role mapping:

| Role | Permissions |
|---|---|
| `viewer` | `read`, `use` |
| `editor` | `read`, `use`, `write` |
| `admin` | `read`, `use`, `write`, `manage` |

### 13.2 Who can create and decide

| Actor | Behavior |
|---|---|
| Workspace owner | Creates a `pending` request; team owner approves |
| Workspace admin / platform administrator | Creates and is silently approved |
| Team owner | Approver for the default `workspace.share` flow |
| Non-`manage` user | `403 approval_forbidden` |

The requester never supplies a flow or approver list. The default flow has one
`team_owner` step. If the requester is that owner, the normal self-approval
rule returns the request as `approved`.

### 13.3 Result

After approval:

- Workspace `visibility` becomes `shared`;
- active Workspace grants other than the owner's grant are replaced by the
  request grants;
- `GET /v1/workspaces/{id}/members` contains the new user / team rows;
- granted users can see the Workspace in `GET /v1/workspaces`.

Rejected, cancelled, and expired requests do not change visibility or grants.

### 13.4 Errors

| Status | Code | Cause |
|---|---|---|
| `403` | `approval_forbidden` | caller lacks Workspace `manage` |
| `404` | `workspace_not_found` | target Workspace missing |
| `409` | `approval_already_pending` | another request is pending |
| `422` | `approval_payload_invalid` | invalid role, subject, or member |
| `422` | `approval_team_required` | team sharing without a team |
| `422` | `approval_target_unsupported` | unsupported target type |

### 13.5 CUI checklist

- Use `POST /v1/approvals` for Team / Specified sharing; do not call
  `POST /v1/workspaces/{id}/grants` (does not exist).
- Show a pending approval card while `status=pending`.
- For Workspace admins, consume the returned `approved` DTO and refresh
  members immediately.
- On `approval.approved` / `approval.rejected` / `approval.cancelled` /
  `approval.expired`, invalidate the Workspace list and members queries.
- Keep `approval.id` for cancel.
