# Approval API

R-25 exposes first-class share approval requests under `/v1/approvals`.
R-43 adds `target_type=workspace`. The approval state machine is shared by
Computer and Workspace; only target resolution, payload validation and grant
projection differ.

## Flow

The backend resolves the approval flow from the business key
`target_type`, `request_type=share`, `action=grant`. Clients never send a
flow or approver list.

| `target_type` | Default flow | Target authorization |
|---|---|---|
| `computer` | `computer.share` | Computer owner |
| `workspace` | `workspace.share` | Workspace `manage` |

The default flow has one `team_owner` step. If the requester is that owner,
the request is finalized immediately and returned as `approved`.

For Workspace, an owner still enters the normal approval flow. A caller with
Workspace `manage` who is not the owner (Workspace admin or platform
administrator) is finalized silently and returned as `approved`.

## Endpoints

| Method | Path | Description |
|---|---|---|
| POST | `/v1/approvals` | Create a share request |
| GET | `/v1/approvals` | List visible requests |
| GET | `/v1/approvals/{approval_id}` | Read one request |
| POST | `/v1/approvals/{approval_id}/approve` | Approve a pending request |
| POST | `/v1/approvals/{approval_id}/reject` | Reject a pending request |
| POST | `/v1/approvals/{approval_id}/cancel` | Cancel a pending request |

## Create

### Computer target

```json
{
  "target_type": "computer",
  "target_id": "cmp_xxx",
  "request_type": "share",
  "action": "grant",
  "payload": {
    "visibility": "team",
    "member_ids": [],
    "reason": "team work"
  }
}
```

- `visibility` is `team` or `members`.
- `visibility=members` uses `member_ids`; each value must be an active team
  member user ID.
- `payload` is frozen as the request snapshot.
- `target_name` is not accepted in requests. It is a read-only display field
  resolved from the target; it is empty when the target is missing.
- `201` returns the approval DTO, including `target_name`:

```json
{"id":"apr_xxx","target_id":"cmp_xxx","target_name":"Mac Studio","status":"pending"}
```

### Workspace target

```json
{
  "target_type": "workspace",
  "target_id": "ws_xxx",
  "request_type": "share",
  "action": "grant",
  "payload": {
    "visibility": "members",
    "members": [
      {"subject_type": "user", "subject_id": "user_aaa", "role": "editor"},
      {"subject_type": "user", "subject_id": "user_bbb", "role": "viewer"}
    ],
    "reason": "research collaboration"
  }
}
```

Workspace payload rules:

- `visibility` is `team` or `members`; it is not the Workspace model
  `visibility` field;
- `visibility=team` shares with the Workspace team and must have a
  `team_id`; a user-scoped Workspace that still has a `team_id` is allowed;
- `visibility=members` accepts `members[]` with
  `subject_type=user`, `subject_id` and `role`;
- every member must be an active member of the Workspace team;
- the requester cannot be listed as a member;
- duplicate user IDs are merged by the backend;
- role mapping:

| Role | Workspace permissions |
|---|---|
| `viewer` | `read`, `use` |
| `editor` | `read`, `use`, `write` |
| `admin` | `read`, `use`, `write`, `manage` |

- an unknown role or subject returns `422`;
- `target_name` is resolved from the Workspace and is read-only.

`201` returns the same Approval DTO:

```json
{
  "id": "apr_xxx",
  "target_type": "workspace",
  "target_id": "ws_xxx",
  "target_name": "Research Notes",
  "status": "pending",
  "flow_slug": "workspace.share",
  "flow_version": 1
}
```

## Workspace finalization

When a Workspace share request is approved:

- the Workspace `visibility` becomes `shared`;
- active Workspace grants other than the owner's grant are replaced by the
  payload grants;
- user grants use the role mapping above;
- `visibility=team` writes one team grant with `read` and `use`;
- grants store `approval_request_id` and `granted_by`;
- the owner grant is preserved.

Rejected, cancelled or expired requests do not change Workspace visibility
and do not write grants.

The existing Workspace APIs reflect the result:

```http
GET /v1/workspaces/{id}/members
GET /v1/workspaces
```

`GET /members` exposes the owner and active grants; a user with the new grant
can see the Workspace in `GET /v1/workspaces`.

## Approve / Reject

Approve:

```json
{"reason":""}
```

```http
POST /v1/approvals/{approval_id}/approve
```

Reject:

```json
{"reason":"not in scope"}
```

```http
POST /v1/approvals/{approval_id}/reject
```

The `reason` field is optional for both routes. Only a current approver may
call them; the service also verifies the live team owner for `team_owner`
steps.

## Cancel

```json
{"reason":"no longer needed"}
```

The requester or a system administrator may cancel a pending request.

## List

`GET /v1/approvals?status=pending&page=1&page_size=20`

Response uses the shared page envelope:

```json
{
  "data": [],
  "total": 0,
  "page": 1,
  "page_size": 20
}
```

All list responses use the same envelope. Do not introduce a second page
shape in client data adapters.

## Scopes

- `approval:approvals:write:own`
- `approval:approvals:read:own`
- `approval:approvals:decide:own`
- `approval:approvals:read:all`
- `approval:approvals:manage`

Route scopes are coarse; the service re-checks requester, approver, team owner
and administrator identity.

## Errors

Errors use `{ "error": "code", "error_description": "..." }`. Stable codes
include `approval_already_pending`, `approval_not_pending`,
`approval_conflict`, `approval_finalizing`, `approval_flow_not_found`,
`approval_no_approvers`, `approval_payload_invalid`,
`approval_team_required`, `approval_approver_unsupported`,
`approval_finalize_rollback_failed`, `approval_target_unsupported`,
`approval_forbidden`, `computer_not_found` and `workspace_not_found`.

Workspace-specific failures:

| Status | Code | Cause |
|---|---|---|
| `403` | `approval_forbidden` | caller has no Workspace `manage` |
| `404` | `workspace_not_found` | target Workspace does not exist |
| `422` | `approval_target_unsupported` | unregistered `target_type` |
| `422` | `approval_payload_invalid` | invalid role, subject, visibility or member |
| `422` | `approval_team_required` | `visibility=team` without a Workspace team |

## Event invalidation

The backend publishes:

- `approval.requested`
- `approval.approved`
- `approval.rejected`
- `approval.cancelled`
- `approval.expired`

Event payload includes `approval_id`, `target_type`, `target_id`,
`request_type`, `action`, `status`, `flow_slug`, `flow_version`,
`requested_by`, `team_id`, `current_step`, `current_approvers`,
`decided_by`, `reason` and `at`. A client can invalidate the approval list
and the target (Computer or Workspace) on these events. For Workspace, also
invalidate `GET /v1/workspaces` and `GET /v1/workspaces/{id}/members` after
`approval.approved`.

## Client data layer

Use the shared CUI `Page<T>` normalizer (`paginate()`), not a second list
envelope. Rejection reasons are exposed as `decision_reason`; clients should
not parse `history` themselves.

## Self-approval

The requester cannot choose an approver. When the resolved `team_owner` is
the requester, the step is auto-approved and the request can be returned as
`approved` immediately with a final history entry marked `auto=true`.

## Existing database upgrade

Normal server startup creates missing tables but does not add columns or
indexes to existing tables. For an existing installation, run the unified
migration command from the application directory before starting the server:

```bash
yao migrate --name __yao.approval_flows
yao migrate --name __yao.approval_requests
yao migrate --name __yao.access_grants
```

`yao migrate --name` is idempotent for these models. `--force` is only the
production-mode guard; `--reset` is destructive and is not required for R-25.


## Workspace CUI checklist

- Team / Specified sharing has no direct grant endpoint; create an approval
  with `target_type=workspace`.
- Use the target `visibility` (`team` or `members`) in the approval payload,
  not the Workspace model `visibility`.
- Render pending requests from `GET /v1/approvals?target_type=workspace`.
- Approve requests are decided by the live team owner; do not render an
  approver picker.
- Workspace `manage` users other than the owner receive `approved`
  immediately; render the refreshed members/grants instead of a pending card.
- Persist the returned `approval.id` for cancel; cancel only works while
  `status=pending`.
- Handle `approval_already_pending` by opening the existing pending request.
- On `approval.approved`, refresh members and the Workspace list.
