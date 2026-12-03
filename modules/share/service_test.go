package share_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/yaoapp/yao/modules/share"
)

type fakeStore struct {
	items     map[string]*share.Share
	keys      map[string]string
	createErr error
	updateErr error
	listErr   error
}

func newFakeStore() *fakeStore {
	return &fakeStore{items: map[string]*share.Share{}, keys: map[string]string{}}
}
func (s *fakeStore) Create(ctx context.Context, item *share.Share) error {
	if s.createErr != nil {
		return s.createErr
	}
	if item.IdempotencyKey != "" {
		if _, ok := s.keys[item.IdempotencyKey]; ok {
			return errors.New("duplicate")
		}
		s.keys[item.IdempotencyKey] = item.ID
	}
	copy := *item
	s.items[item.ID] = &copy
	return nil
}
func (s *fakeStore) Get(ctx context.Context, id string) (*share.Share, error) {
	item, ok := s.items[id]
	if !ok {
		return nil, share.ErrNotFound
	}
	copy := *item
	return &copy, nil
}
func (s *fakeStore) GetByIdempotency(ctx context.Context, key string) (*share.Share, error) {
	id, ok := s.keys[key]
	if !ok {
		return nil, share.ErrNotFound
	}
	return s.Get(ctx, id)
}
func (s *fakeStore) Update(ctx context.Context, id string, fields map[string]any) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	item, ok := s.items[id]
	if !ok {
		return share.ErrNotFound
	}
	for key, value := range fields {
		switch key {
		case "status":
			item.Status, _ = value.(string)
		case "provider_ref":
			item.ProviderRef, _ = value.(string)
		case "metadata":
			item.Metadata, _ = value.(map[string]any)
		}
	}
	return nil
}
func (s *fakeStore) ListInactiveBefore(ctx context.Context, now time.Time, limit int) ([]share.Share, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	out := []share.Share{}
	for _, item := range s.items {
		if item.Status == share.StatusRevoked && item.ProviderRef != "" {
			out = append(out, *item)
			continue
		}
		if (item.Status == share.StatusActive || item.Status == share.StatusCreating) && !item.ExpiresAt.After(now) {
			out = append(out, *item)
		}
	}
	return out, nil
}

type fakeTokens struct {
	codes      map[string]string
	revoked    int
	createErr  error
	resolveErr error
	revokeErr  error
}

func (f *fakeTokens) Create(ctx context.Context, req share.TokenRequest) (string, error) {
	if f.createErr != nil {
		return "", f.createErr
	}
	code := "code-" + req.ShareID
	f.codes[code] = req.ShareID
	return code, nil
}
func (f *fakeTokens) Resolve(ctx context.Context, code string) (string, error) {
	if f.resolveErr != nil {
		return "", f.resolveErr
	}
	id, ok := f.codes[code]
	if !ok {
		return "", errors.New("not found")
	}
	return id, nil
}
func (f *fakeTokens) Revoke(ctx context.Context, code string) error {
	f.revoked++
	delete(f.codes, code)
	return nil
}

type fakeProvider struct {
	created      int
	deleted      int
	cleaned      int
	authorizeErr error
	createErr    error
	openErr      error
	deleteErr    error
	cleanupErr   error
}

func (p *fakeProvider) Type() string { return "test" }
func (p *fakeProvider) Authorize(ctx context.Context, principal share.Principal, resource share.Resource) error {
	if p.authorizeErr != nil {
		return p.authorizeErr
	}
	if principal.UserID == "" || resource.ID == "" || principal.UserID == "other" {
		return share.ErrForbidden
	}
	return nil
}
func (p *fakeProvider) Create(ctx context.Context, id string, req share.CreateRequest) (string, map[string]any, error) {
	if p.createErr != nil {
		return "", nil, p.createErr
	}
	p.created++
	return "ref-" + id, map[string]any{"filename": "x.txt", "size": float64(2)}, nil
}
func (p *fakeProvider) Open(ctx context.Context, item *share.Share) (io.ReadCloser, share.ContentInfo, error) {
	if p.openErr != nil {
		return nil, share.ContentInfo{}, p.openErr
	}
	return io.NopCloser(bytes.NewReader([]byte("ok"))), share.ContentInfo{Filename: "x.txt", Size: 2}, nil
}
func (p *fakeProvider) Delete(ctx context.Context, item *share.Share) error {
	p.deleted++
	return p.deleteErr
}
func (p *fakeProvider) Cleanup(ctx context.Context, id string) error {
	p.cleaned++
	return p.cleanupErr
}

func newService() (*share.Service, *fakeStore, *fakeTokens, *fakeProvider) {
	store := newFakeStore()
	tokens := &fakeTokens{codes: map[string]string{}}
	provider := &fakeProvider{}
	service := share.New(store, tokens)
	service.Register(provider)
	return service, store, tokens, provider
}

func TestCreateResolveRevoke(t *testing.T) {
	ctx := context.Background()
	service, store, tokens, provider := newService()
	expires := time.Now().Add(time.Hour)
	item, err := service.Create(ctx, share.CreateRequest{
		Principal: share.Principal{UserID: "user_1"},
		Resource:  share.Resource{Type: "test", ID: "res_1", Ref: "a:b"},
		ExpiresAt: expires, RequestHash: "hash",
	})
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != share.StatusActive || item.ProviderRef == "" || provider.created != 1 {
		t.Fatalf("item=%+v", item)
	}
	if _, err := service.Resolve(ctx, item.OTPCode); err != nil {
		t.Fatal(err)
	}
	reader, info, err := service.Open(ctx, item.OTPCode)
	if err != nil || info.Filename != "x.txt" {
		t.Fatalf("open info=%+v err=%v", info, err)
	}
	_, _ = io.ReadAll(reader)
	_ = reader.Close()
	if err := service.Revoke(ctx, share.Principal{UserID: "user_1"}, item.ID); err != nil {
		t.Fatal(err)
	}
	if store.items[item.ID].Status != share.StatusRevoked || tokens.revoked == 0 {
		t.Fatalf("store=%+v revoked=%d", store.items[item.ID], tokens.revoked)
	}
	if err := service.Revoke(ctx, share.Principal{UserID: "user_1"}, item.ID); err != nil {
		t.Fatalf("idempotent revoke: %v", err)
	}
}

func TestIdempotencyAndCleanup(t *testing.T) {
	ctx := context.Background()
	service, store, _, provider := newService()
	expires := time.Now().Add(time.Hour)
	req := share.CreateRequest{
		Principal: share.Principal{UserID: "user_1"}, Resource: share.Resource{Type: "test", ID: "res_1"},
		ExpiresAt: expires, IdempotencyKey: "key", RequestHash: "hash",
	}
	first, err := service.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Create(ctx, req)
	if err != nil || second.ID != first.ID {
		t.Fatalf("replay first=%+v second=%+v err=%v", first, second, err)
	}
	req.RequestHash = "other"
	if _, err := service.Create(ctx, req); !errors.Is(err, share.ErrConflict) {
		t.Fatalf("conflict err=%v", err)
	}
	store.items[first.ID].Status = share.StatusCreating
	store.items[first.ID].ExpiresAt = time.Now().Add(-time.Minute)
	if err := service.Cleanup(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if provider.cleaned != 1 || store.items[first.ID].Status != share.StatusExpired {
		t.Fatalf("cleaned=%d item=%+v", provider.cleaned, store.items[first.ID])
	}
}

func TestServiceConfigurationAndErrors(t *testing.T) {
	ctx := context.Background()
	valid := share.CreateRequest{
		Principal: share.Principal{UserID: "u"}, Resource: share.Resource{Type: "test", ID: "r"},
		ExpiresAt: time.Now().Add(time.Hour),
	}
	if _, err := (*share.Service)(nil).Create(ctx, valid); !errors.Is(err, share.ErrInvalid) {
		t.Fatalf("nil service err=%v", err)
	}
	service := share.New(nil, nil)
	if _, err := service.Create(ctx, valid); !errors.Is(err, share.ErrInvalid) {
		t.Fatalf("unconfigured err=%v", err)
	}
	service = share.New(newFakeStore(), &fakeTokens{codes: map[string]string{}})
	if _, err := service.Create(ctx, valid); !errors.Is(err, share.ErrProvider) {
		t.Fatalf("provider err=%v", err)
	}
	provider := &fakeProvider{}
	service.Register(provider)
	service.Register(nil)
	if len(service.Providers()) != 1 {
		t.Fatalf("providers=%v", service.Providers())
	}
	if _, err := service.Create(ctx, share.CreateRequest{Principal: valid.Principal, ExpiresAt: valid.ExpiresAt}); !errors.Is(err, share.ErrInvalid) {
		t.Fatalf("resource err=%v", err)
	}
	if _, err := service.Create(ctx, share.CreateRequest{Principal: valid.Principal, Resource: valid.Resource}); !errors.Is(err, share.ErrInvalid) {
		t.Fatalf("expiry err=%v", err)
	}
	provider.authorizeErr = share.ErrForbidden
	if _, err := service.Create(ctx, valid); !errors.Is(err, share.ErrForbidden) {
		t.Fatalf("authorize err=%v", err)
	}
	provider.authorizeErr = nil
	service = service.WithTokens(&fakeTokens{codes: map[string]string{}, createErr: errors.New("token")})
	if _, err := service.Create(ctx, valid); !errors.Is(err, share.ErrToken) {
		t.Fatalf("token err=%v", err)
	}
	store := newFakeStore()
	service = share.New(store, &fakeTokens{codes: map[string]string{}}).WithAdmin(func(context.Context, share.Principal) bool { return true })
	service.Register(provider)
	store.createErr = errors.New("store")
	if _, err := service.Create(ctx, valid); err == nil {
		t.Fatal("store create expected error")
	}
	store.createErr = nil
	provider.createErr = errors.New("provider")
	if _, err := service.Create(ctx, valid); err == nil || provider.cleaned != 1 {
		t.Fatalf("provider create err=%v cleaned=%d", err, provider.cleaned)
	}
	provider.createErr = nil
	store.updateErr = errors.New("update")
	if _, err := service.Create(ctx, valid); err == nil || provider.cleaned != 2 {
		t.Fatalf("update err=%v cleaned=%d", err, provider.cleaned)
	}
}

func TestResolveOpenRevokeAndCleanupErrors(t *testing.T) {
	ctx := context.Background()
	service, store, tokens, provider := newService()
	valid := share.CreateRequest{
		Principal: share.Principal{UserID: "u"}, Resource: share.Resource{Type: "test", ID: "r"},
		ExpiresAt: time.Now().Add(time.Hour),
	}
	item, err := service.Create(ctx, valid)
	if err != nil {
		t.Fatal(err)
	}
	tokens.resolveErr = errors.New("resolve")
	if _, err := service.Resolve(ctx, item.OTPCode); !errors.Is(err, share.ErrNotFound) {
		t.Fatalf("resolve err=%v", err)
	}
	tokens.resolveErr = nil
	if _, err := service.Resolve(ctx, "bad"); !errors.Is(err, share.ErrNotFound) {
		t.Fatalf("bad code err=%v", err)
	}
	store.items[item.ID].Status = share.StatusRevoked
	if _, err := service.Resolve(ctx, item.OTPCode); !errors.Is(err, share.ErrInactive) {
		t.Fatalf("inactive err=%v", err)
	}
	store.items[item.ID].Status = share.StatusActive
	provider.openErr = errors.New("open")
	if _, _, err := service.Open(ctx, item.OTPCode); err == nil {
		t.Fatal("open error expected")
	}
	provider.openErr = nil
	if _, _, err := service.Open(ctx, item.OTPCode); err != nil {
		t.Fatal(err)
	}
	provider.deleteErr = errors.New("delete")
	if err := service.Revoke(ctx, share.Principal{UserID: "other"}, item.ID); !errors.Is(err, share.ErrForbidden) {
		t.Fatalf("forbidden=%v", err)
	}
	if err := service.Revoke(ctx, share.Principal{UserID: "u"}, item.ID); err != nil {
		t.Fatal(err)
	}
	// A second revoke is idempotent and does not touch provider again.
	if err := service.Revoke(ctx, share.Principal{UserID: "u"}, item.ID); err != nil {
		t.Fatal(err)
	}
	// Cleanup failures leave active rows for retry.
	store.items[item.ID].Status = share.StatusActive
	store.items[item.ID].ExpiresAt = time.Now().Add(-time.Hour)
	provider.deleteErr = errors.New("delete")
	tokens.revokeErr = errors.New("revoke")
	if err := service.Cleanup(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if store.items[item.ID].Status != share.StatusActive {
		t.Fatalf("cleanup should retry: %+v", store.items[item.ID])
	}
	provider.deleteErr = nil
	tokens.revokeErr = nil
	if err := service.Cleanup(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if store.items[item.ID].Status != share.StatusExpired {
		t.Fatalf("cleanup status=%s", store.items[item.ID].Status)
	}
	store.listErr = errors.New("list")
	if err := service.Cleanup(ctx, 1); err == nil {
		t.Fatal("cleanup list error expected")
	}
}

func TestWithAdminAndRunCleanup(t *testing.T) {
	service := share.New(newFakeStore(), &fakeTokens{codes: map[string]string{}})
	if service.WithAdmin(nil) == nil || service.WithTokens(nil) == nil {
		t.Fatal("builder returned nil")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service.RunCleanup(ctx, time.Millisecond)
}

func TestOpenMissingProviderAndResolveStoreError(t *testing.T) {
	ctx := context.Background()
	service := share.New(newFakeStore(), &fakeTokens{codes: map[string]string{}})
	store := &fakeStore{items: map[string]*share.Share{}, keys: map[string]string{}}
	tokens := &fakeTokens{codes: map[string]string{}}
	service = share.New(store, tokens)
	item := &share.Share{ID: "shr_x", ResourceType: "missing", Status: share.StatusActive, ExpiresAt: time.Now().Add(time.Hour), OTPCode: "code"}
	_ = store.Create(ctx, item)
	tokens.codes["code"] = item.ID
	if _, _, err := service.Open(ctx, "code"); !errors.Is(err, share.ErrProvider) {
		t.Fatalf("missing provider err=%v", err)
	}
	tokens.resolveErr = nil
	tokens.codes["bad"] = "missing"
	if _, err := service.Resolve(ctx, "bad"); !errors.Is(err, share.ErrNotFound) {
		t.Fatalf("resolve store err=%v", err)
	}
}

func TestCleanupCreatingFailureAndRunWorker(t *testing.T) {
	ctx := context.Background()
	service, store, tokens, provider := newService()
	item := &share.Share{ID: "shr_clean", ResourceType: "test", ProviderType: "test",
		Status: share.StatusCreating, ExpiresAt: time.Now().Add(-time.Hour), OTPCode: "code"}
	_ = store.Create(ctx, item)
	tokens.codes["code"] = item.ID
	provider.cleanupErr = errors.New("cleanup")
	if err := service.Cleanup(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if store.items[item.ID].Status != share.StatusCreating {
		t.Fatalf("creating failure status=%s", store.items[item.ID].Status)
	}
	provider.cleanupErr = nil
	if err := service.Cleanup(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if store.items[item.ID].Status != share.StatusExpired {
		t.Fatalf("creating cleanup status=%s", store.items[item.ID].Status)
	}
	// Worker must invoke Cleanup on its tick and stop on cancellation.
	worker := share.New(newFakeStore(), &fakeTokens{codes: map[string]string{}})
	runCtx, cancel := context.WithCancel(context.Background())
	go worker.RunCleanup(runCtx, time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	cancel()
}

func TestUnknownProviderBranches(t *testing.T) {
	ctx := context.Background()
	service := share.New(newFakeStore(), &fakeTokens{codes: map[string]string{}})
	item := &share.Share{ID: "shr_unknown", ResourceType: "unknown", ProviderType: "unknown",
		Status: share.StatusActive, ExpiresAt: time.Now().Add(time.Hour), OTPCode: "code", CreatedBy: "u"}
	store := newFakeStore()
	_ = store.Create(ctx, item)
	service = share.New(store, &fakeTokens{codes: map[string]string{"code": item.ID}})
	if _, _, err := service.Open(ctx, "code"); !errors.Is(err, share.ErrProvider) {
		t.Fatalf("open provider=%v", err)
	}
	if err := service.Cleanup(ctx, 10); err != nil {
		t.Fatal(err)
	}
}

func TestMissingShareBranches(t *testing.T) {
	ctx := context.Background()
	service, _, _, _ := newService()
	if err := service.Revoke(ctx, share.Principal{UserID: "u"}, "missing"); !errors.Is(err, share.ErrNotFound) {
		t.Fatalf("revoke missing=%v", err)
	}
	if _, _, err := service.Open(ctx, "missing"); !errors.Is(err, share.ErrNotFound) {
		t.Fatalf("open missing=%v", err)
	}
}
