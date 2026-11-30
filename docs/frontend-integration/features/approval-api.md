# Approval API

R-25 exposes first-class computer-share approval requests under `/v1/approvals`.

## Flow

The backend resolves the approval flow from the business key
`target_type=computer`, `request_type=share`, `action=grant`. Clients never
send a flow or approver list. The default `computer.share` flow has one
`team_owner` step. If the requester is that owner, the request is finalized
immediately and returned as `approved`.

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

- `target_name` is not accepted in the create request. Responses include it
  as a read-only display field resolved from the target Computer; it is not
  authorization and is empty when the target is missing.
- `visibility` is `team` or `members`.
- `members` requires active team member user IDs.
- `payload` is frozen as the request snapshot.
- `201` returns the approval DTO, including `target_name`:

```json
{"id":"apr_xxx","target_id":"cmp_xxx","target_name":"Mac Studio","status":"pending"}
```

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
`approval_team_required`, `approval_approver_unsupported` and
`approval_finalize_rollback_failed`.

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
and the target Computer on these events.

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
