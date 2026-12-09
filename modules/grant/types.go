// Package grant provides the generic resource-authorization asset used by
// approval and resource modules.
package grant

import (
	"context"
	"errors"
	"time"

	commontypes "github.com/yaoapp/yao/modules/types"
)

// Resource and subject constants mirror the access_grants model.
const (
	ResourceApp        = "app"
	ResourceBot        = "bot"
	ResourceSession    = "session"
	ResourceBoard      = "board"
	ResourceComputer   = "computer"
	ResourceWorkspace  = "workspace"
	ResourceResource   = "resource"
	ResourceVault      = "vault"
	ResourceVaultGroup = "vault_group"
	ResourceVaultItem  = "vault_item"

	SubjectUser    = "user"
	SubjectTeam    = "team"
	SubjectRole    = "role"
	SubjectSession = "session"
	SubjectBot     = "bot"
	SubjectApp     = "app"

	StatusActive  = "active"
	StatusRevoked = "revoked"
	StatusExpired = "expired"

	// PermissionUse is the computer share permission used by R-25.
	PermissionUse = "use"
	// PermissionShare allows creating anonymous share links for a resource.
	PermissionShare = "share"
)

// Errors returned by the grant service.
var (
	ErrInvalid     = errors.New("invalid grant")
	ErrNotFound    = errors.New("grant not found")
	ErrConflict    = errors.New("grant conflict")
	ErrRollback    = errors.New("grant rollback failed")
	ErrUnsupported = errors.New("unsupported grant")
)

// Subject identifies the authorized principal(s).
type Subject struct {
	UserID string
	TeamID string // non-empty also matches team grants
	RoleID string // reserved
}

// Resource identifies the protected object.
type Resource struct {
	Type string
	ID   string
}

// AccessRequest asks whether a subject may perform permissions on a resource.
type AccessRequest struct {
	Subject     Subject
	Resource    Resource
	Permissions []string
}

// Decision is the authorization result.
type Decision struct {
	Allowed     bool
	Permissions []string
	GrantIDs    []string
	Sources     []string
	ExpiresAt   *time.Time
	Missing     []string
}

// Filter filters the management list.
type Filter struct {
	ResourceType string
	ResourceID   string
	SubjectType  string
	SubjectID    string
	Permission   string
	Status       string
	commontypes.Pagination
}

// Grant is one access_grants row.
type Grant struct {
	ID                string         `json:"id"`
	ResourceType      string         `json:"resource_type"`
	ResourceID        string         `json:"resource_id"`
	SubjectType       string         `json:"subject_type"`
	SubjectID         string         `json:"subject_id"`
	Permissions       []string       `json:"permissions"`
	Status            string         `json:"status"`
	ActiveKey         string         `json:"active_key,omitempty"`
	ApprovalRequestID string         `json:"approval_request_id,omitempty"`
	GrantedBy         string         `json:"granted_by,omitempty"`
	ExpiresAt         *time.Time     `json:"expires_at,omitempty"`
	Metadata          map[string]any `json:"metadata,omitempty"`
	CreatedAt         time.Time      `json:"created_at,omitempty"`
	UpdatedAt         time.Time      `json:"updated_at,omitempty"`
}

// GrantInput is an idempotent EnsureActive request.
type GrantInput struct {
	ResourceType      string
	ResourceID        string
	SubjectType       string
	SubjectID         string
	Permissions       []string
	ApprovalRequestID string
	GrantedBy         string
	ExpiresAt         *time.Time
	Metadata          map[string]any
}

// Change records the side effect required to roll back EnsureActive.
type Change struct {
	Grant    *Grant
	Previous *Grant
	Created  bool
}

// Authorizer is the read-side grant capability.
type Authorizer interface {
	Authorize(ctx context.Context, req AccessRequest) (Decision, error)
	AuthorizeMany(ctx context.Context, subject Subject, resourceType string, resourceIDs []string, permissions ...string) (map[string]Decision, error)
	ListAccessibleIDs(ctx context.Context, subject Subject, resourceType string, permission string, limit int) ([]string, error)
}

// Writer is the write-side grant capability used by Approval.
type Writer interface {
	EnsureActive(ctx context.Context, input GrantInput) (Change, error)
	Rollback(ctx context.Context, change Change) error
	Revoke(ctx context.Context, id string, actorID string, reason string) (*Grant, error)
}

// API is the combined grant capability exposed to callers.
type API interface {
	Authorizer
	Writer
	List(ctx context.Context, filter Filter) (commontypes.Page[Grant], error)
}
