// Package approval implements the R-25 approval flow, request state machine,
// finalization and access-grant projection.
package approval

import (
	"context"
	"errors"
	"time"

	"github.com/yaoapp/kun/maps"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	commontypes "github.com/yaoapp/yao/modules/types"
)

const (
	TargetTypeComputer = "computer"
	RequestTypeShare   = "share"
	ActionGrant        = "grant"

	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"
	StatusExpired   = "expired"

	FlowStatusDraft    = "draft"
	FlowStatusActive   = "active"
	FlowStatusArchived = "archived"

	ScopeSystem = "system"
	ScopeTeam   = "team"
	ScopeUser   = "user"

	ApproverTeamOwner = "team_owner"
	ApproverUser      = "user"
	ApproverRole      = "role"

	ModeAny = "any"
	ModeAll = "all"

	DecisionApprove = "approve"
	DecisionReject  = "reject"
	DecisionCancel  = "cancel"
	DecisionExpire  = "expire"

	ActorTypeUser   = "user"
	ActorTypeSystem = "system"

	ActorRoleTeamOwner = "team:owner"
	ActorRoleRequester = "requester"
	ActorRoleSystem    = "system"

	EventTypeRequested = "approval.requested"
	EventTypeApproved  = "approval.approved"
	EventTypeRejected  = "approval.rejected"
	EventTypeCancelled = "approval.cancelled"
	EventTypeExpired   = "approval.expired"
)

// Errors returned by the approval service.
var (
	ErrInvalid             = errors.New("invalid approval")
	ErrNotFound            = errors.New("approval not found")
	ErrForbidden           = errors.New("approval forbidden")
	ErrAlreadyPending      = errors.New("approval already pending")
	ErrNotPending          = errors.New("approval is not pending")
	ErrConflict            = errors.New("approval conflict")
	ErrFinalizing          = errors.New("approval is finalizing")
	ErrFlowNotFound        = errors.New("approval flow not found")
	ErrFlowInvalid         = errors.New("approval flow invalid")
	ErrNoApprovers         = errors.New("approval has no approvers")
	ErrTeamRequired        = errors.New("approval team is required")
	ErrApproverUnsupported = errors.New("approver type is not supported")
	ErrComputerNotFound    = errors.New("approval target computer not found")
	ErrWorkspaceNotFound   = errors.New("approval target workspace not found")
	ErrPayloadInvalid      = errors.New("approval payload invalid")
	ErrRollbackFailed      = errors.New("approval finalization rollback failed")
)

// Actor is the authenticated caller passed from the HTTP layer.
type Actor struct {
	UserID  string
	TeamID  string
	IsAdmin bool
}

// FlowKey is the business key used to resolve a flow.
type FlowKey struct {
	TargetType  string
	RequestType string
	Action      string
}

// FlowStep is one ordered approval step.
type FlowStep struct {
	StepNo        int            `json:"step_no"`
	Name          string         `json:"name"`
	ApproverType  string         `json:"approver_type"`
	ApproverID    string         `json:"approver_id,omitempty"`
	Mode          string         `json:"mode"`
	RequiredCount int            `json:"required_count,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// Flow is the versioned flow definition and request snapshot.
type Flow struct {
	ID          string         `json:"id"`
	Slug        string         `json:"slug"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Version     int            `json:"version"`
	Status      string         `json:"status,omitempty"`
	TargetType  string         `json:"target_type"`
	RequestType string         `json:"request_type"`
	Action      string         `json:"action"`
	Scope       string         `json:"scope"`
	TeamID      string         `json:"team_id,omitempty"`
	Steps       []FlowStep     `json:"steps"`
	ExpiresIn   *int           `json:"expires_in,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// HistoryEntry is one immutable action record.
type HistoryEntry struct {
	StepNo    int       `json:"step_no"`
	StepName  string    `json:"step_name"`
	Decision  string    `json:"decision"`
	ActorType string    `json:"actor_type"`
	ActorID   string    `json:"actor_id"`
	ActorRole string    `json:"actor_role,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	At        time.Time `json:"at"`
	Revision  int       `json:"revision"`
	Auto      bool      `json:"auto,omitempty"`
}

// ApprovalRequest is the persisted request.
type ApprovalRequest struct {
	ID               string
	TargetType       string
	TargetID         string
	RequestType      string
	Action           string
	Status           string
	RequestedBy      string
	SessionID        string
	BotID            string
	TeamID           string
	CurrentStep      int
	CurrentApprovers []string
	Flow             *Flow
	History          []HistoryEntry
	Payload          map[string]any
	FlowID           string
	FlowSlug         string
	FlowVersion      int
	Revision         int
	ExpiresAt        *time.Time
	DecidedAt        *time.Time
	DecidedBy        string
	FinalizingAt     *time.Time
	PendingKey       string
	Metadata         map[string]any
	I18n             map[string]any
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// ApprovalDTO is the public approval response.
type ApprovalDTO struct {
	ID               string         `json:"id"`
	TargetType       string         `json:"target_type"`
	TargetID         string         `json:"target_id"`
	TargetName       string         `json:"target_name,omitempty"`
	RequestType      string         `json:"request_type"`
	Action           string         `json:"action"`
	Status           string         `json:"status"`
	RequestedBy      string         `json:"requested_by"`
	TeamID           *string        `json:"team_id"`
	FlowSlug         string         `json:"flow_slug,omitempty"`
	FlowVersion      int            `json:"flow_version,omitempty"`
	CurrentStep      int            `json:"current_step"`
	CurrentApprovers []string       `json:"current_approvers"`
	Payload          map[string]any `json:"payload"`
	History          []HistoryEntry `json:"history"`
	ExpiresAt        *time.Time     `json:"expires_at"`
	DecidedAt        *time.Time     `json:"decided_at"`
	DecidedBy        string         `json:"decided_by,omitempty"`
	DecisionReason   string         `json:"decision_reason,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	I18n             map[string]any `json:"__i18n,omitempty"`
}

// CreateRequest is the public create payload.
type CreateRequest struct {
	TargetType  string         `json:"target_type"`
	TargetID    string         `json:"target_id"`
	RequestType string         `json:"request_type"`
	Action      string         `json:"action"`
	Payload     map[string]any `json:"payload"`
	TeamID      string         `json:"team_id,omitempty"`
}

// RequestFilter filters approval lists.
type RequestFilter struct {
	Status      string
	TargetType  string
	TargetID    string
	RequestType string
	Action      string
	RequestedBy string
	TeamID      string
	commontypes.Pagination
}

// DecisionRequest is one approve/reject action.
type DecisionRequest struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

// RequestWhere is the supported CAS condition set.
type RequestWhere struct {
	ID                  string
	Status              string
	Revision            *int
	FinalizingAtIsNull  bool
	FinalizingAtNotNull bool
	PendingKey          string
}

// ComputerReader is the Computer capability required by approval.
type ComputerReader interface {
	Get(ctx context.Context, id string) (*computertypes.Computer, error)
	SetVisibility(ctx context.Context, id, visibility string) (*computertypes.Computer, error)
}

// TeamDirectory resolves team ownership and membership.
type TeamDirectory interface {
	IsTeamOwner(ctx context.Context, teamID, userID string) (bool, error)
	TeamOwnerID(ctx context.Context, teamID string) (string, error)
	IsTeamMember(ctx context.Context, teamID, userID string) (bool, error)
}

// FlowStore resolves and activates flows.
type FlowStore interface {
	ResolveActive(ctx context.Context, key FlowKey, teamID string) (*Flow, error)
	Activate(ctx context.Context, flow *Flow) error
}

// RequestStore persists approval requests and CAS transitions.
type RequestStore interface {
	Create(ctx context.Context, task *ApprovalRequest) error
	Get(ctx context.Context, id string) (*ApprovalRequest, error)
	List(ctx context.Context, filter RequestFilter) ([]*ApprovalRequest, int, error)
	ListDue(ctx context.Context, now time.Time, limit int) ([]*ApprovalRequest, error)
	UpdateWhere(ctx context.Context, where RequestWhere, row maps.MapStrAny) (int, error)
	Delete(ctx context.Context, id string) error
}

// GrantWriter is the narrow grant capability Approval needs.
type GrantWriter interface {
	EnsureActive(ctx context.Context, input grant.GrantInput) (grant.Change, error)
	Rollback(ctx context.Context, change grant.Change) error
}

// EventPublisher publishes approval events.
type EventPublisher interface {
	Publish(ctx context.Context, eventType string, payload any)
}

// IDGenerator creates approval and flow IDs.
type IDGenerator interface {
	ApprovalID() string
	FlowID() string
}
