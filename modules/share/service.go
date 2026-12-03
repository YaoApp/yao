package share

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

// Service dispatches share operations to registered providers.
type Service struct {
	mu        sync.RWMutex
	providers map[string]Provider
	store     Store
	tokens    TokenStore
	now       func() time.Time
	admin     func(context.Context, Principal) bool
}

// New creates a share service.
func New(store Store, tokens TokenStore) *Service {
	return &Service{
		providers: map[string]Provider{},
		store:     store,
		tokens:    tokens,
		now:       func() time.Time { return time.Now().UTC() },
	}
}

// WithTokens sets the OTP-backed token store.
func (s *Service) WithTokens(tokens TokenStore) *Service {
	s.tokens = tokens
	return s
}

// WithAdmin sets the platform administrator resolver.
func (s *Service) WithAdmin(admin func(context.Context, Principal) bool) *Service {
	s.admin = admin
	return s
}

// Register registers a provider. A later registration replaces the previous one.
func (s *Service) Register(provider Provider) {
	if s == nil || provider == nil || provider.Type() == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers[provider.Type()] = provider
}

// Providers returns registered provider types.
func (s *Service) Providers() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.providers))
	for key := range s.providers {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func (s *Service) provider(resourceType string) (Provider, error) {
	s.mu.RLock()
	provider := s.providers[resourceType]
	s.mu.RUnlock()
	if provider == nil {
		return nil, fmt.Errorf("%w: %s", ErrProvider, resourceType)
	}
	return provider, nil
}

// Create authorizes a provider and stores one active share.
func (s *Service) Create(ctx context.Context, req CreateRequest) (*Share, error) {
	if s == nil || s.store == nil || s.tokens == nil {
		return nil, fmt.Errorf("%w: service is not configured", ErrInvalid)
	}
	if req.Resource.Type == "" || req.Resource.ID == "" {
		return nil, fmt.Errorf("%w: resource is required", ErrInvalid)
	}
	if req.ExpiresAt.IsZero() || !req.ExpiresAt.After(s.now()) {
		return nil, fmt.Errorf("%w: expires_at must be in the future", ErrInvalid)
	}
	provider, err := s.provider(req.Resource.Type)
	if err != nil {
		return nil, err
	}
	if err := provider.Authorize(ctx, req.Principal, req.Resource); err != nil {
		return nil, err
	}

	key := ""
	if req.IdempotencyKey != "" {
		sum := sha256.Sum256([]byte(req.Principal.UserID + "\n" + req.IdempotencyKey))
		key = hex.EncodeToString(sum[:])
		if existing, findErr := s.store.GetByIdempotency(ctx, key); findErr == nil {
			if existing.RequestHash != "" && req.RequestHash != "" && existing.RequestHash != req.RequestHash {
				return nil, fmt.Errorf("%w: idempotency key reused with a different request", ErrConflict)
			}
			switch existing.Status {
			case StatusCreating:
				return nil, ErrPending
			case StatusActive:
				return existing, nil
			default:
				return nil, ErrInactive
			}
		}
	}

	id := newShareID()
	code, err := s.tokens.Create(ctx, TokenRequest{
		UserID: req.Principal.UserID, TeamID: req.Principal.TeamID,
		ShareID: id, ExpiresAt: req.ExpiresAt,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrToken, err)
	}
	item := &Share{
		ID: id, ResourceType: req.Resource.Type, ResourceID: req.Resource.ID,
		ResourceRef: req.Resource.Ref, ProviderType: provider.Type(), OTPCode: code,
		CreatedBy: req.Principal.UserID, IdempotencyKey: key, RequestHash: req.RequestHash,
		ExpiresAt: req.ExpiresAt, Status: StatusCreating, Metadata: cloneMetadata(req.Metadata),
	}
	if err := s.store.Create(ctx, item); err != nil {
		_ = s.tokens.Revoke(ctx, code)
		if key != "" {
			if existing, findErr := s.store.GetByIdempotency(ctx, key); findErr == nil {
				switch existing.Status {
				case StatusCreating:
					return nil, ErrPending
				case StatusActive:
					return existing, nil
				}
			}
		}
		return nil, err
	}
	ref, metadata, err := provider.Create(ctx, id, req)
	if err != nil {
		_ = s.tokens.Revoke(ctx, code)
		_ = provider.Cleanup(ctx, id)
		_ = s.store.Update(ctx, id, map[string]any{"status": StatusRevoked})
		return nil, err
	}
	fields := map[string]any{
		"provider_ref": ref, "status": StatusActive,
	}
	if metadata != nil {
		fields["metadata"] = metadata
	}
	if err := s.store.Update(ctx, id, fields); err != nil {
		_ = provider.Cleanup(ctx, id)
		_ = s.tokens.Revoke(ctx, code)
		return nil, err
	}
	item.ProviderRef = ref
	item.Status = StatusActive
	if metadata != nil {
		item.Metadata = metadata
	}
	return item, nil
}

// Resolve resolves an OTP code to an active share.
func (s *Service) Resolve(ctx context.Context, code string) (*Share, error) {
	if s == nil || s.tokens == nil || s.store == nil {
		return nil, ErrNotFound
	}
	shareID, err := s.tokens.Resolve(ctx, code)
	if err != nil {
		return nil, ErrNotFound
	}
	item, err := s.store.Get(ctx, shareID)
	if err != nil {
		return nil, ErrNotFound
	}
	if item.Status != StatusActive || !item.ExpiresAt.After(s.now()) {
		return nil, ErrInactive
	}
	return item, nil
}

// Open resolves a code and streams provider content.
func (s *Service) Open(ctx context.Context, code string) (io.ReadCloser, ContentInfo, error) {
	item, err := s.Resolve(ctx, code)
	if err != nil {
		return nil, ContentInfo{}, err
	}
	provider, err := s.provider(item.ProviderType)
	if err != nil {
		return nil, ContentInfo{}, err
	}
	return provider.Open(ctx, item)
}

// Revoke revokes one share. It is idempotent for already revoked shares.
func (s *Service) Revoke(ctx context.Context, p Principal, id string) error {
	if s == nil || s.store == nil {
		return ErrNotFound
	}
	item, err := s.store.Get(ctx, id)
	if err != nil {
		return ErrNotFound
	}
	if item.Status == StatusRevoked {
		return nil
	}
	allowed := item.CreatedBy == p.UserID || (s.admin != nil && s.admin(ctx, p))
	if !allowed {
		provider, providerErr := s.provider(item.ProviderType)
		if providerErr != nil {
			return ErrForbidden
		}
		if err := provider.Authorize(ctx, p, Resource{Type: item.ResourceType, ID: item.ResourceID, Ref: item.ResourceRef}); err != nil {
			return ErrForbidden
		}
	}
	_ = s.tokens.Revoke(ctx, item.OTPCode)
	if provider, providerErr := s.provider(item.ProviderType); providerErr == nil {
		_ = provider.Delete(ctx, item)
	}
	return s.store.Update(ctx, id, map[string]any{"status": StatusRevoked})
}

// Cleanup expires shares and removes provider/OTP data.
func (s *Service) Cleanup(ctx context.Context, limit int) error {
	if s == nil || s.store == nil {
		return nil
	}
	items, err := s.store.ListInactiveBefore(ctx, s.now(), limit)
	if err != nil {
		return err
	}
	for i := range items {
		item := &items[i]
		_ = s.tokens.Revoke(ctx, item.OTPCode)
		provider, providerErr := s.provider(item.ProviderType)
		if providerErr != nil {
			continue
		}
		if item.Status == StatusCreating {
			if err := provider.Cleanup(ctx, item.ID); err != nil {
				continue
			}
			_ = s.store.Update(ctx, item.ID, map[string]any{"status": StatusExpired})
			continue
		}
		if err := provider.Delete(ctx, item); err != nil {
			continue
		}
		if item.Status == StatusRevoked {
			_ = s.store.Update(ctx, item.ID, map[string]any{"provider_ref": ""})
			continue
		}
		_ = s.store.Update(ctx, item.ID, map[string]any{"status": StatusExpired})
	}
	return nil
}

// RunCleanup periodically expires shares until ctx is cancelled.
func (s *Service) RunCleanup(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.Cleanup(ctx, 200)
		}
	}
}

func cloneMetadata(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func newShareID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "shr_" + fmt.Sprint(time.Now().UnixNano())
	}
	return "shr_" + hex.EncodeToString(buf)
}
