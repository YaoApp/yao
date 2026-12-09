// Package share provides the generic token-capability layer used by resource
// providers. It is intentionally independent from grants: a grant authorizes a
// subject, while a share authorizes possession of an opaque OTP code.
package share

import (
	"context"
	"errors"
	"io"
	"time"
)

const (
	StatusCreating = "creating"
	StatusActive   = "active"
	StatusExpired  = "expired"
	StatusRevoked  = "revoked"
)

var (
	ErrNotFound  = errors.New("share not found")
	ErrForbidden = errors.New("share forbidden")
	ErrInvalid   = errors.New("invalid share")
	ErrConflict  = errors.New("share conflict")
	ErrPending   = errors.New("share is being created")
	ErrInactive  = errors.New("share is not active")
	ErrProvider  = errors.New("share provider not found")
	ErrToken     = errors.New("share token service unavailable")
)

// Resource identifies the object a share points to.
type Resource struct {
	Type string
	ID   string
	Ref  string
}

// Principal is the caller context used by providers for authorization.
type Principal struct {
	UserID string
	TeamID string
}

// CreateRequest asks for a share to be created.
type CreateRequest struct {
	Principal      Principal
	Resource       Resource
	ExpiresAt      time.Time
	IdempotencyKey string
	RequestHash    string
	Metadata       map[string]any
}

// Share is one generic share row.
type Share struct {
	ID             string         `json:"id"`
	ResourceType   string         `json:"resource_type"`
	ResourceID     string         `json:"resource_id"`
	ResourceRef    string         `json:"resource_ref"`
	ProviderType   string         `json:"provider_type"`
	ProviderRef    string         `json:"provider_ref"`
	OTPCode        string         `json:"-"`
	CreatedBy      string         `json:"created_by"`
	IdempotencyKey string         `json:"-"`
	RequestHash    string         `json:"-"`
	ExpiresAt      time.Time      `json:"expires_at"`
	Status         string         `json:"status"`
	Metadata       map[string]any `json:"metadata,omitempty"`
	CreatedAt      time.Time      `json:"created_at,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at,omitempty"`
}

// ContentInfo describes a provider stream.
type ContentInfo struct {
	Filename    string
	ContentType string
	Size        int64
}

// Provider materializes and serves one resource type.
type Provider interface {
	Type() string
	Authorize(ctx context.Context, p Principal, resource Resource) error
	Create(ctx context.Context, shareID string, req CreateRequest) (providerRef string, metadata map[string]any, err error)
	Open(ctx context.Context, item *Share) (io.ReadCloser, ContentInfo, error)
	Delete(ctx context.Context, item *Share) error
	Cleanup(ctx context.Context, shareID string) error
}

// Store persists shares.
type Store interface {
	Create(ctx context.Context, item *Share) error
	Get(ctx context.Context, id string) (*Share, error)
	GetByIdempotency(ctx context.Context, key string) (*Share, error)
	Update(ctx context.Context, id string, fields map[string]any) error
	ListInactiveBefore(ctx context.Context, now time.Time, limit int) ([]Share, error)
}

// TokenRequest creates an existing OTP-backed token for a share.
type TokenRequest struct {
	UserID    string
	TeamID    string
	ShareID   string
	ExpiresAt time.Time
}

// TokenStore is the existing OTP service adapter; it is not a new token store.
type TokenStore interface {
	Create(ctx context.Context, req TokenRequest) (string, error)
	Resolve(ctx context.Context, code string) (string, error)
	Revoke(ctx context.Context, code string) error
}
