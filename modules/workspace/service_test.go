package workspace_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	taiws "github.com/yaoapp/tai-golang/types"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	workspace "github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
)

type fakeStore struct {
	items     map[string]*wstypes.Workspace
	idem      map[string]*wstypes.Workspace
	revoked   int
	listErr   error
	getErr    error
	createErr error
	updateErr error
	deleteErr error
	idemErr   error
}

func newFakeStore() *fakeStore {
	return &fakeStore{items: map[string]*wstypes.Workspace{}, idem: map[string]*wstypes.Workspace{}}
}

func (s *fakeStore) List(ctx context.Context, filter wstypes.Filter) ([]wstypes.Workspace, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	out := []wstypes.Workspace{}
	for _, item := range s.items {
		if filter.ComputerID != "" && item.ComputerID != filter.ComputerID {
			continue
		}
		if filter.UserID != "" && item.UserID != filter.UserID {
			if len(filter.IDs) == 0 || !contains(filter.IDs, item.ID) {
				continue
			}
		}
		if len(filter.IDs) > 0 && !contains(filter.IDs, item.ID) {
			continue
		}
		out = append(out, *item)
	}
	return out, nil
}

func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func (s *fakeStore) Get(ctx context.Context, id string) (*wstypes.Workspace, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	item, ok := s.items[id]
	if !ok {
		return nil, workspace.ErrNotFound
	}
	copy := *item
	return &copy, nil
}

func (s *fakeStore) GetByIdempotency(ctx context.Context, key string) (*wstypes.Workspace, error) {
	if s.idemErr != nil {
		return nil, s.idemErr
	}
	item, ok := s.idem[key]
	if !ok {
		return nil, workspace.ErrNotFound
	}
	copy := *item
	return &copy, nil
}

func (s *fakeStore) Create(ctx context.Context, item *wstypes.Workspace, key, hash string) error {
	if s.createErr != nil {
		return s.createErr
	}
	copy := *item
	s.items[item.ID] = &copy
	if key != "" {
		s.idem[key] = &copy
	}
	return nil
}

func (s *fakeStore) Update(ctx context.Context, id string, fields map[string]interface{}) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	item, ok := s.items[id]
	if !ok {
		return workspace.ErrNotFound
	}
	if value, ok := fields["name"].(string); ok {
		item.Name = value
	}
	if value, ok := fields["description"].(string); ok {
		item.Description = value
	}
	if value, ok := fields["visibility"].(string); ok {
		item.Visibility = value
	}
	if value, ok := fields["status"].(string); ok {
		item.Status = value
	}
	if value, ok := fields["remote_id"].(string); ok {
		item.RemoteID = value
	}
	if value, ok := fields["metadata"].(map[string]any); ok {
		item.Metadata = value
	}
	if value, ok := fields["listed"].(bool); ok {
		item.Listed = value
	}
	if value, ok := fields["position"].(int); ok {
		item.Position = value
	}
	if value, ok := fields["pinned"].(bool); ok {
		item.Pinned = value
	}
	return nil
}

func (s *fakeStore) Delete(ctx context.Context, id string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	if _, ok := s.items[id]; !ok {
		return workspace.ErrNotFound
	}
	delete(s.items, id)
	return nil
}

type fakeAccess struct {
	allowed        bool
	admin          bool
	computerDenied bool
	revoked        int
	ids            []string
	listErr        error
	authErr        error
	revokeErr      error
}

func (a *fakeAccess) IsAdmin(ctx context.Context, p workspace.Principal) bool { return a.admin }

func (a *fakeAccess) AuthorizeWorkspace(ctx context.Context, p workspace.Principal, item *wstypes.Workspace, permissions ...string) error {
	if a.authErr != nil {
		return a.authErr
	}
	if a.allowed {
		return nil
	}
	return workspace.ErrForbidden
}
func (a *fakeAccess) AuthorizeComputer(ctx context.Context, p workspace.Principal, id string, permissions ...string) error {
	if a.computerDenied {
		return workspace.ErrForbidden
	}
	if a.allowed {
		return nil
	}
	return workspace.ErrForbidden
}
func (a *fakeAccess) ListAccessibleWorkspaceIDs(ctx context.Context, p workspace.Principal, permission string, limit int) ([]string, error) {
	if a.listErr != nil {
		return nil, a.listErr
	}
	return a.ids, nil
}
func (a *fakeAccess) RevokeWorkspaceGrants(ctx context.Context, p workspace.Principal, workspaceID string) error {
	if a.revokeErr != nil {
		return a.revokeErr
	}
	a.revoked++
	return nil
}

type fakeComputers struct{ item *computertypes.Computer }

func (c *fakeComputers) Get(ctx context.Context, id string) (*computertypes.Computer, error) {
	if c.item == nil || c.item.ID != id {
		return nil, errors.New("computer not found")
	}
	copy := *c.item
	return &copy, nil
}

func testService(store workspace.Store, access workspace.Access) *workspace.Service {
	return workspace.New().
		WithStore(store).
		WithAccess(access).
		WithComputers(&fakeComputers{item: &computertypes.Computer{ID: "cmp_1", NodeID: "node_1", UserID: "user_1"}})
}

func baseWorkspace() *wstypes.Workspace {
	return &wstypes.Workspace{
		ID: "ws_1", Name: "One", Scope: wstypes.ScopeUser, Visibility: wstypes.VisibilityPrivate,
		ComputerID: "cmp_1", Status: wstypes.StatusActive, Listed: true, UserID: "user_1",
		UpdatedAt: time.Now(),
	}
}

func TestListMergesOwnedAndShared(t *testing.T) {
	store := newFakeStore()
	store.items["ws_1"] = baseWorkspace()
	store.items["ws_2"] = &wstypes.Workspace{ID: "ws_2", Name: "Two", ComputerID: "cmp_1", Status: wstypes.StatusActive, Listed: true, UserID: "other"}
	page, err := testService(store, &fakeAccess{allowed: true}).List(context.Background(), workspace.Principal{UserID: "user_1"}, wstypes.Filter{Page: 1, PageSize: 20})
	if err != nil || page.Total != 1 || len(page.Data) != 1 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	store.items["ws_2"].ID = "ws_2"
	// The fake access does not advertise shared IDs; enforce own-only behavior.
	page, err = testService(store, &fakeAccess{}).List(context.Background(), workspace.Principal{UserID: "user_1"}, wstypes.Filter{})
	if err != nil || page.Total != 1 || page.Data[0].ID != "ws_1" {
		t.Fatalf("own page=%+v err=%v", page, err)
	}
}

func TestGetAndUpdate(t *testing.T) {
	store := newFakeStore()
	store.items["ws_1"] = baseWorkspace()
	svc := testService(store, &fakeAccess{})
	ctx := context.Background()
	if _, err := svc.Get(ctx, workspace.Principal{UserID: "other"}, "ws_1"); !errors.Is(err, workspace.ErrForbidden) {
		t.Fatalf("forbidden err=%v", err)
	}
	name := "Renamed"
	desc := "description"
	item, err := svc.Update(ctx, workspace.Principal{UserID: "user_1"}, "ws_1", wstypes.UpdateRequest{Name: &name, Description: &desc})
	if err != nil || item.Name != name || item.Description != desc {
		t.Fatalf("updated=%+v err=%v", item, err)
	}
	if _, err := svc.Update(ctx, workspace.Principal{UserID: "user_1"}, "ws_1", wstypes.UpdateRequest{Visibility: strptr("bad")}); !errors.Is(err, workspace.ErrInvalid) {
		t.Fatalf("invalid visibility err=%v", err)
	}
}

func strptr(value string) *string { return &value }

func TestCreateValidationAndNoRuntime(t *testing.T) {
	store := newFakeStore()
	svc := testService(store, &fakeAccess{allowed: true})
	ctx := context.Background()
	_, err := svc.Create(ctx, workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{}, workspace.CreateOptions{})
	if !errors.Is(err, workspace.ErrInvalid) {
		t.Fatalf("invalid err=%v", err)
	}
	_, err = svc.Create(ctx, workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_missing"}, workspace.CreateOptions{})
	if err == nil {
		t.Fatal("expected computer error")
	}
	_, err = svc.Create(ctx, workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{})
	if !errors.Is(err, workspace.ErrRuntimeUnavailable) {
		t.Fatalf("runtime error=%v", err)
	}
}

func TestDeleteAndCascade(t *testing.T) {
	store := newFakeStore()
	store.items["ws_1"] = baseWorkspace()
	store.items["ws_2"] = &wstypes.Workspace{ID: "ws_2", Name: "Two", ComputerID: "cmp_1", Status: wstypes.StatusActive, UserID: "user_1"}
	access := &fakeAccess{allowed: true}
	svc := testService(store, access)
	ctx := context.Background()
	if err := svc.Delete(ctx, workspace.Principal{UserID: "user_1"}, "ws_1"); err != nil {
		t.Fatal(err)
	}
	if access.revoked != 1 || len(store.items) != 1 {
		t.Fatalf("revoked=%d items=%d", access.revoked, len(store.items))
	}
	count, err := svc.CountByComputer(ctx, "cmp_1")
	if err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	result, err := svc.DeleteByComputer(ctx, workspace.Principal{UserID: "user_1"}, "cmp_1", wstypes.CascadeOptions{SkipRuntime: true})
	if err != nil || result.Deleted != 1 || result.GrantsRevoked != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestOpenErrorsAndSystem(t *testing.T) {
	store := newFakeStore()
	store.items["ws_1"] = &wstypes.Workspace{ID: "ws_1", Name: "One", ComputerID: "cmp_1", UserID: "user_1", Status: wstypes.StatusProvisioning}
	svc := testService(store, &fakeAccess{})
	ctx := context.Background()
	if _, err := svc.Open(ctx, workspace.Principal{UserID: "user_1"}, "ws_1", workspace.OpenOptions{}); !errors.Is(err, workspace.ErrNotReady) {
		t.Fatalf("not ready err=%v", err)
	}
	if _, err := svc.OpenSystem(ctx, "ws_1", workspace.OpenOptions{}); !errors.Is(err, workspace.ErrNotReady) {
		t.Fatalf("system not ready err=%v", err)
	}
	if _, err := svc.Check(ctx, workspace.Principal{UserID: "other"}, "ws_1", "manage"); !errors.Is(err, workspace.ErrForbidden) {
		t.Fatalf("check err=%v", err)
	}
	if _, err := svc.Check(ctx, workspace.Principal{UserID: "user_1"}, "ws_1", "manage"); err != nil {
		t.Fatalf("check owner err=%v", err)
	}
}

func TestRequestHashAndHelpers(t *testing.T) {
	a := workspace.RequestHash(wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"})
	b := workspace.RequestHash(wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"})
	if a == "" || a != b {
		t.Fatalf("hash=%q", a)
	}
	if workspace.RequestHash(wstypes.CreateRequest{Name: "y", ComputerID: "cmp_1"}) == a {
		t.Fatal("hash should differ")
	}
}

type fakeRuntime struct {
	createErr error
	openErr   error
	deleteErr error
	listErr   error
	entries   []taiws.RegistryEntry
	workspace taiws.Workspace
}

type fakeWorkspace struct {
	taiws.Workspace
	id   string
	meta taiws.Meta
}

func (w *fakeWorkspace) ID() string       { return w.id }
func (w *fakeWorkspace) Meta() taiws.Meta { return w.meta }
func (w *fakeWorkspace) UpdateMeta(ctx context.Context, meta taiws.Meta) error {
	w.meta = meta
	return nil
}
func (w *fakeWorkspace) Close() error { return nil }

func (r *fakeRuntime) List(ctx context.Context, nodeID string, opts taiws.ListOptions) ([]taiws.RegistryEntry, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	return r.entries, nil
}
func (r *fakeRuntime) Create(ctx context.Context, nodeID string, meta taiws.Meta) (taiws.Workspace, error) {
	if r.createErr != nil {
		return nil, r.createErr
	}
	return r.workspace, nil
}
func (r *fakeRuntime) Open(ctx context.Context, nodeID, workspaceID, branch string) (taiws.Workspace, error) {
	if r.openErr != nil {
		return nil, r.openErr
	}
	return r.workspace, nil
}
func (r *fakeRuntime) Delete(ctx context.Context, nodeID, workspaceID string) error {
	return r.deleteErr
}

func TestCreateRuntimeFailureAndReplay(t *testing.T) {
	store := newFakeStore()
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{createErr: errors.New("create failed")})
	ctx := context.Background()
	_, err := svc.Create(ctx, workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "key-1", RequestHash: "hash-1"})
	if err == nil {
		t.Fatal("expected runtime failure")
	}
	if len(store.items) != 1 {
		t.Fatalf("claim missing: %+v", store.items)
	}
	for _, item := range store.items {
		if item.Metadata["_provisioning_state"] != "failed" {
			t.Fatalf("state=%+v", item.Metadata)
		}
	}
	// failed claim is retryable with the same key
	_, err = svc.Create(ctx, workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "key-1", RequestHash: "hash-1"})
	if err == nil {
		t.Fatal("expected second runtime failure")
	}
}

func TestReplayCreateStates(t *testing.T) {
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "remote-1"
	item.Metadata = map[string]any{"_provisioning_state": "created", "_request_hash": "h"}
	store.items[item.ID] = item
	store.idem[workspace.IdempotencyKey("user:user_1", "key")] = item
	svc := testService(store, &fakeAccess{allowed: true})
	result, err := svc.Create(context.Background(), workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "One", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "key", RequestHash: "h"})
	if err != nil || result.Created || result.Workspace.ID != "ws_1" {
		t.Fatalf("replay=%+v err=%v", result, err)
	}
	if _, err := svc.Create(context.Background(), workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "One", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "key", RequestHash: "different"}); !errors.Is(err, workspace.ErrConflict) {
		t.Fatalf("hash mismatch err=%v", err)
	}
	item.Metadata["_provisioning_state"] = "creating"
	if _, err := svc.Create(context.Background(), workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "One", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "key", RequestHash: "h"}); !errors.Is(err, workspace.ErrNotReady) {
		t.Fatalf("creating err=%v", err)
	}
	item.Metadata["_provisioning_state"] = "unknown"
	if _, err := svc.Create(context.Background(), workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "One", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "key", RequestHash: "h"}); !errors.Is(err, workspace.ErrNotReady) {
		t.Fatalf("unknown err=%v", err)
	}
}

func TestOpenRuntimeAndUpdateErrors(t *testing.T) {
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "ws_remote"
	item.Scope = wstypes.ScopeUser
	store.items[item.ID] = item
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{openErr: errors.New("open failed")})
	ctx := context.Background()
	if _, err := svc.Open(ctx, workspace.Principal{UserID: "user_1"}, item.ID, workspace.OpenOptions{Mode: workspace.AccessRead}); err == nil {
		t.Fatal("expected open failure")
	}
	if _, err := svc.OpenSystem(ctx, item.ID, workspace.OpenOptions{}); err == nil {
		t.Fatal("expected system open failure")
	}
	name := "renamed"
	if _, err := svc.Update(ctx, workspace.Principal{UserID: "user_1"}, item.ID, wstypes.UpdateRequest{Name: &name}); err == nil {
		t.Fatal("expected update runtime failure")
	}
	store.getErr = nil
	store.items[item.ID] = item
	success := testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{workspace: &fakeWorkspace{id: "ws_remote", meta: taiws.Meta{Name: "old", Owner: "user:user_1"}}})
	if updated, err := success.Update(ctx, workspace.Principal{UserID: "user_1"}, item.ID, wstypes.UpdateRequest{Name: &name}); err != nil || updated.Name != name {
		t.Fatalf("update=%+v err=%v", updated, err)
	}
	svc = testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{deleteErr: errors.New("delete failed")})
	if err := svc.Delete(ctx, workspace.Principal{UserID: "user_1"}, item.ID); err == nil {
		t.Fatal("expected delete runtime failure")
	}
	if _, err := svc.CountByComputer(ctx, "cmp_1"); err != nil {
		t.Fatal(err)
	}
	result, err := svc.DeleteByComputer(ctx, workspace.Principal{UserID: "user_1"}, "cmp_1", wstypes.CascadeOptions{})
	if err != nil || result.RuntimeFailed != 1 || result.Deleted != 1 {
		t.Fatalf("cascade=%+v err=%v", result, err)
	}
}

func TestListSharedAndOpenFS(t *testing.T) {
	store := newFakeStore()
	store.items["ws_1"] = baseWorkspace()
	store.items["ws_2"] = &wstypes.Workspace{ID: "ws_2", Name: "Two", ComputerID: "cmp_1", Status: wstypes.StatusActive, Listed: true, UserID: "other"}
	svc := testService(store, &fakeAccess{allowed: true, ids: []string{"ws_2"}})
	page, err := svc.List(context.Background(), workspace.Principal{UserID: "user_1"}, wstypes.Filter{})
	if err != nil || page.Total != 2 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	// OpenFS is intentionally a read path; missing remote is the expected error here.
	if _, err := svc.OpenFS(context.Background(), workspace.Principal{UserID: "user_1"}, "ws_1", workspace.OpenOptions{}); !errors.Is(err, workspace.ErrNotReady) {
		t.Fatalf("openfs err=%v", err)
	}
}

func TestServiceErrorPaths(t *testing.T) {
	ctx := context.Background()
	principal := workspace.Principal{UserID: "user_1"}
	// nil store
	if _, err := (&workspace.Service{}).List(ctx, principal, wstypes.Filter{}); !errors.Is(err, workspace.ErrInvalid) {
		t.Fatalf("nil store list err=%v", err)
	}
	store := newFakeStore()
	store.items["ws_1"] = baseWorkspace()
	store.listErr = errors.New("list")
	svc := testService(store, &fakeAccess{})
	if _, err := svc.List(ctx, principal, wstypes.Filter{}); err == nil {
		t.Fatal("expected list error")
	}
	store.listErr = nil
	store.getErr = errors.New("get")
	if _, err := svc.Get(ctx, principal, "ws_1"); err == nil {
		t.Fatal("expected get error")
	}
	store.getErr = nil
	store.updateErr = errors.New("update")
	if _, err := svc.Update(ctx, principal, "ws_1", wstypes.UpdateRequest{Description: ptr("x")}); err == nil {
		t.Fatal("expected update error")
	}
	store.updateErr = nil
	store.deleteErr = errors.New("delete")
	if err := svc.Delete(ctx, principal, "ws_1"); err == nil {
		t.Fatal("expected delete error")
	}
	store.deleteErr = nil
	store.idemErr = errors.New("idem")
	if _, err := svc.Create(ctx, principal, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "k"}); err == nil {
		t.Fatal("expected idem error")
	}
	store.idemErr = nil
	store.createErr = errors.New("create")
	if _, err := svc.Create(ctx, principal, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{}); err == nil {
		t.Fatal("expected create error")
	}
}

func ptr(value string) *string { return &value }

func TestCascadeErrorsAndAccessErrors(t *testing.T) {
	ctx := context.Background()
	principal := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "remote-1"
	store.items[item.ID] = item
	access := &fakeAccess{allowed: true, listErr: errors.New("list access")}
	svc := testService(store, access)
	if _, err := svc.List(ctx, principal, wstypes.Filter{}); err == nil {
		t.Fatal("expected access list error")
	}
	access.listErr = nil
	access.revokeErr = errors.New("revoke")
	if err := svc.Delete(ctx, principal, item.ID); err == nil {
		t.Fatal("expected revoke error")
	}
	access.revokeErr = nil
	store.listErr = errors.New("cascade list")
	if _, err := svc.DeleteByComputer(ctx, principal, "cmp_1", wstypes.CascadeOptions{SkipRuntime: true}); err == nil {
		t.Fatal("expected cascade list error")
	}
}

func TestOpenHigherErrorPaths(t *testing.T) {
	ctx := context.Background()
	principal := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "remote-1"
	store.items[item.ID] = item
	svc := testService(store, &fakeAccess{allowed: true})
	// no runtime configured
	if _, err := svc.Open(ctx, principal, item.ID, workspace.OpenOptions{}); !errors.Is(err, workspace.ErrRuntimeUnavailable) {
		t.Fatalf("runtime nil err=%v", err)
	}
	svc = svc.WithRuntime(&fakeRuntime{})
	if _, err := svc.Open(ctx, principal, "missing", workspace.OpenOptions{}); !errors.Is(err, workspace.ErrNotFound) {
		t.Fatalf("missing open err=%v", err)
	}
	// Computer reader missing node
	item.ComputerID = "cmp_missing"
	store.items[item.ID] = item
	if _, err := svc.Open(ctx, principal, item.ID, workspace.OpenOptions{}); err == nil {
		t.Fatal("expected computer failure")
	}
}

func TestUpdateAllMutableFieldsAndListFilters(t *testing.T) {
	ctx := context.Background()
	principal := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	item := baseWorkspace()
	store.items[item.ID] = item
	svc := testService(store, &fakeAccess{allowed: true})
	name, desc, visibility := "n", "d", wstypes.VisibilityShared
	position, pinned, listed := 3, true, true
	updated, err := svc.Update(ctx, principal, item.ID, wstypes.UpdateRequest{
		Name: &name, Description: &desc, Visibility: &visibility,
		Position: &position, Pinned: &pinned, Listed: &listed,
		Metadata: map[string]any{"k": "v"},
	})
	if err != nil || updated.Name != name || updated.Description != desc || updated.Visibility != visibility || updated.Position != position || !updated.Pinned || !updated.Listed {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	store.items["ws_2"] = &wstypes.Workspace{ID: "ws_2", Name: "Two", ComputerID: "cmp_1", Status: wstypes.StatusActive, Listed: false, UserID: "user_1"}
	page, err := svc.List(ctx, principal, wstypes.Filter{ComputerID: "cmp_1", Scope: wstypes.ScopeUser, Status: wstypes.StatusActive, Page: 2, PageSize: 1})
	if err != nil || page.Total != 1 || page.Page != 2 {
		t.Fatalf("filtered page=%+v err=%v", page, err)
	}
}

func TestAccessAndRuntimeEmptyBranches(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	store.items["ws_1"] = baseWorkspace()
	svc := testService(store, nil)
	// nil access denies non-owner operations.
	if _, err := svc.Check(ctx, workspace.Principal{UserID: "other"}, "ws_1", "read"); !errors.Is(err, workspace.ErrForbidden) {
		t.Fatalf("nil access err=%v", err)
	}
	svc = testService(store, &fakeAccess{allowed: true})
	item := store.items["ws_1"]
	item.RemoteID = "remote"
	store.items["ws_1"] = item
	// Runtime not configured, but computer reader exists; Open should report runtime.
	if _, err := svc.Open(ctx, workspace.Principal{UserID: "user_1"}, "ws_1", workspace.OpenOptions{}); !errors.Is(err, workspace.ErrRuntimeUnavailable) {
		t.Fatalf("open runtime err=%v", err)
	}
}

func TestOpenSystemStoreErrorAndCountError(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	store.getErr = errors.New("get")
	svc := testService(store, &fakeAccess{})
	if _, err := svc.OpenSystem(ctx, "ws_1", workspace.OpenOptions{}); err == nil {
		t.Fatal("expected open system store error")
	}
	store.getErr = nil
	store.listErr = errors.New("list")
	if _, err := svc.CountByComputer(ctx, "cmp_1"); err == nil {
		t.Fatal("expected count error")
	}
	store.listErr = nil
	if _, err := (&workspace.Service{}).List(ctx, workspace.Principal{UserID: "u"}, wstypes.Filter{}); err == nil {
		t.Fatal("expected nil store error")
	}
}

func TestAuthorizeComputerNilAndCreateAccessErrors(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	svc := testService(store, nil)
	if _, err := svc.Create(ctx, workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{}); err == nil {
		t.Fatal("expected access error")
	}
	svc = testService(store, &fakeAccess{authErr: errors.New("auth")})
	if _, err := svc.Create(ctx, workspace.Principal{UserID: "user_1"}, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{}); err == nil {
		t.Fatal("expected auth error")
	}
}

func TestCreateRuntimeSuccessStoreFailures(t *testing.T) {
	ctx := context.Background()
	principal := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	rt := &fakeRuntime{workspace: &fakeWorkspace{id: "remote-created"}}
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(rt)
	created, err := svc.Create(ctx, principal, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{})
	if err != nil || !created.Created || created.Workspace.RemoteID != "remote-created" {
		t.Fatalf("created=%+v err=%v", created, err)
	}
	if _, err := svc.OpenSystem(ctx, created.Workspace.ID, workspace.OpenOptions{}); err != nil {
		t.Fatalf("system open: %v", err)
	}
	h, err := svc.Open(ctx, principal, created.Workspace.ID, workspace.OpenOptions{Mode: workspace.AccessWrite})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if h.Info == nil || h.ID() != "remote-created" {
		t.Fatalf("handle=%+v", h)
	}
	_ = h.Close()
	if err := svc.Delete(ctx, principal, created.Workspace.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestCreateUpdateFailureAndOpenErrorBranches(t *testing.T) {
	ctx := context.Background()
	principal := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	rt := &fakeRuntime{workspace: &fakeWorkspace{id: "remote"}}
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(rt)
	store.updateErr = errors.New("update")
	_, err := svc.Create(ctx, principal, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{})
	if err == nil {
		t.Fatal("expected update failure")
	}
	store.updateErr = nil
	item := baseWorkspace()
	item.RemoteID = "remote"
	store.items[item.ID] = item
	if _, err := svc.OpenSystem(ctx, item.ID, workspace.OpenOptions{}); err != nil {
		t.Fatalf("open system: %v", err)
	}
	if _, err := svc.Open(ctx, principal, item.ID, workspace.OpenOptions{}); err != nil {
		t.Fatalf("open: %v", err)
	}
}

func TestCascadeRuntimeSuccess(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "remote"
	store.items[item.ID] = item
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{})
	result, err := svc.DeleteByComputer(ctx, workspace.Principal{UserID: "user_1"}, "cmp_1", wstypes.CascadeOptions{})
	if err != nil || result.Deleted != 1 || result.RuntimeFailed != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestCanceledContextBranches(t *testing.T) {
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "remote"
	store.items[item.ID] = item
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{workspace: &fakeWorkspace{id: "remote"}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := workspace.Principal{UserID: "user_1"}
	calls := []func() error{
		func() error { _, err := svc.List(ctx, p, wstypes.Filter{}); return err },
		func() error { _, err := svc.Get(ctx, p, item.ID); return err },
		func() error {
			_, err := svc.Create(ctx, p, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{})
			return err
		},
		func() error { _, err := svc.Update(ctx, p, item.ID, wstypes.UpdateRequest{}); return err },
		func() error { return svc.Delete(ctx, p, item.ID) },
		func() error { _, err := svc.Open(ctx, p, item.ID, workspace.OpenOptions{}); return err },
		func() error { _, err := svc.OpenSystem(ctx, item.ID, workspace.OpenOptions{}); return err },
		func() error { _, err := svc.Check(ctx, p, item.ID, "read"); return err },
		func() error { _, err := svc.CountByComputer(ctx, "cmp_1"); return err },
		func() error { _, err := svc.DeleteByComputer(ctx, p, "cmp_1", wstypes.CascadeOptions{}); return err },
	}
	for i, call := range calls {
		if err := call(); !errors.Is(err, context.Canceled) {
			t.Fatalf("call %d err=%v", i, err)
		}
	}
}

func TestProvisionFailureBranches(t *testing.T) {
	ctx := context.Background()
	p := workspace.Principal{UserID: "user_1"}
	// failProvision store read failure branch.
	store := newFakeStore()
	store.getErr = errors.New("get")
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{createErr: errors.New("boom")})
	if _, err := svc.Create(ctx, p, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{}); err == nil {
		t.Fatal("expected runtime failure")
	}
	// provision succeeds but the final read fails.
	store = newFakeStore()
	store.getErr = errors.New("get final")
	svc = testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{workspace: &fakeWorkspace{id: "remote"}})
	if _, err := svc.Create(ctx, p, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{}); err == nil {
		t.Fatal("expected final read failure")
	}
}

func TestAdditionalOpenAndCheckBranches(t *testing.T) {
	ctx := context.Background()
	p := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "remote"
	store.items[item.ID] = item
	// nil computer reader
	svc := &workspace.Service{}
	svc = svc.WithStore(store).WithAccess(&fakeAccess{allowed: true})
	if _, err := svc.Open(ctx, p, item.ID, workspace.OpenOptions{}); err == nil {
		t.Fatal("expected nil computer error")
	}
	// check store error
	store.getErr = errors.New("check get")
	if _, err := svc.Check(ctx, p, item.ID, "read"); err == nil {
		t.Fatal("expected check error")
	}
}

func TestListBoundaryAndDeleteBranches(t *testing.T) {
	ctx := context.Background()
	p := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "remote"
	store.items[item.ID] = item
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{workspace: &fakeWorkspace{id: "remote"}})
	page, err := svc.List(ctx, p, wstypes.Filter{Page: 99, PageSize: 1})
	if err != nil || len(page.Data) != 0 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	// runtime delete succeeds, then grant revoke works; missing delete store branch
	if err := svc.Delete(ctx, p, item.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := svc.Delete(ctx, p, item.ID); err == nil {
		t.Fatal("expected delete missing error")
	}
}

func TestAdminAndDeleteNilRuntimeBranches(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	store.items["ws_1"] = baseWorkspace()
	store.items["ws_2"] = &wstypes.Workspace{ID: "ws_2", Name: "Two", ComputerID: "cmp_1", Status: wstypes.StatusActive, Listed: true, UserID: "other"}
	svc := testService(store, &fakeAccess{admin: true})
	page, err := svc.List(ctx, workspace.Principal{UserID: "admin"}, wstypes.Filter{})
	if err != nil || page.Total != 2 {
		t.Fatalf("admin page=%+v err=%v", page, err)
	}
	if _, err := svc.Get(ctx, workspace.Principal{UserID: "admin"}, "ws_2"); err != nil {
		t.Fatalf("admin get: %v", err)
	}
	// remote workspace without runtime must not silently delete local metadata
	item := store.items["ws_1"]
	item.RemoteID = "remote"
	store.items["ws_1"] = item
	if err := svc.Delete(ctx, workspace.Principal{UserID: "admin"}, "ws_1"); !errors.Is(err, workspace.ErrRuntimeUnavailable) {
		t.Fatalf("delete nil runtime err=%v", err)
	}
	result, err := svc.DeleteByComputer(ctx, workspace.Principal{UserID: "admin"}, "cmp_1", wstypes.CascadeOptions{})
	if err != nil || result.RuntimeFailed == 0 {
		t.Fatalf("cascade result=%+v err=%v", result, err)
	}
}

func TestHealthCheckAndWorker(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	store.items["ws_active"] = &wstypes.Workspace{ID: "ws_active", Name: "Active", ComputerID: "cmp_1", RemoteID: "remote_active", Status: wstypes.StatusActive, UserID: "user_1"}
	store.items["ws_gone"] = &wstypes.Workspace{ID: "ws_gone", Name: "Gone", ComputerID: "cmp_1", RemoteID: "remote_gone", Status: wstypes.StatusActive, UserID: "user_1"}
	store.items["ws_unknown"] = &wstypes.Workspace{ID: "ws_unknown", Name: "Unknown", ComputerID: "cmp_1", Status: wstypes.StatusProvisioning, UserID: "user_1", Metadata: map[string]any{"_provisioning_state": "unknown"}}
	store.items["ws_ambiguous"] = &wstypes.Workspace{ID: "ws_ambiguous", Name: "Ambiguous", ComputerID: "cmp_1", Status: wstypes.StatusProvisioning, UserID: "user_1", Metadata: map[string]any{"_provisioning_state": "unknown"}}
	rt := &fakeRuntime{entries: []taiws.RegistryEntry{
		{ID: "remote_active", Name: "Active", Owner: "user:user_1"},
		{ID: "remote_unknown", Name: "Unknown", Owner: "user:user_1"},
		{ID: "remote_a", Name: "Ambiguous", Owner: "user:user_1"},
		{ID: "remote_b", Name: "Ambiguous", Owner: "user:user_1"},
	}}
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(rt)
	report, err := svc.HealthCheck(ctx, "cmp_1")
	if err != nil || report.Checked != 4 || report.Active != 2 || report.Suspended != 1 || report.Attached != 1 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	if store.items["ws_gone"].Status != wstypes.StatusSuspended {
		t.Fatalf("gone status=%s", store.items["ws_gone"].Status)
	}
	if store.items["ws_unknown"].RemoteID != "remote_unknown" {
		t.Fatalf("unknown remote=%s", store.items["ws_unknown"].RemoteID)
	}
	if store.items["ws_ambiguous"].RemoteID != "" {
		t.Fatalf("ambiguous attached=%s", store.items["ws_ambiguous"].RemoteID)
	}
	all, err := svc.HealthCheckAll(ctx)
	if err != nil || all.Checked != 4 {
		t.Fatalf("all=%+v err=%v", all, err)
	}
	// runtime failure and missing computer are reported, not panics.
	rt.listErr = errors.New("list failed")
	if _, err := svc.HealthCheck(ctx, "cmp_1"); err == nil {
		t.Fatal("expected list error")
	}
	rt.listErr = nil
	if _, err := svc.HealthCheck(ctx, "cmp_missing"); err == nil {
		t.Fatal("expected computer error")
	}
	workerCtx, cancel := context.WithCancel(ctx)
	cancel()
	svc.RunHealthWorker(workerCtx, time.Millisecond)
}

func TestHealthCheckStateBranches(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	store.items["ws_failed"] = &wstypes.Workspace{ID: "ws_failed", Name: "Failed", ComputerID: "cmp_1", Status: wstypes.StatusProvisioning, UserID: "user_1", Metadata: map[string]any{"_provisioning_state": "failed"}}
	store.items["ws_plain"] = &wstypes.Workspace{ID: "ws_plain", Name: "Plain", ComputerID: "cmp_1", Status: wstypes.StatusProvisioning, UserID: "user_1"}
	store.items["ws_archived"] = &wstypes.Workspace{ID: "ws_archived", Name: "Archived", ComputerID: "cmp_1", RemoteID: "missing", Status: wstypes.StatusArchived, UserID: "user_1"}
	rt := &fakeRuntime{entries: []taiws.RegistryEntry{}}
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(rt)
	report, err := svc.HealthCheck(ctx, "cmp_1")
	if err != nil || len(report.Unknown) < 2 || len(report.RemoteMissing) < 1 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	// nil runtime is reported.
	svc = testService(store, &fakeAccess{allowed: true})
	if _, err := svc.HealthCheck(ctx, "cmp_1"); !errors.Is(err, workspace.ErrRuntimeUnavailable) {
		t.Fatalf("nil runtime err=%v", err)
	}
	// nil store
	if _, err := (&workspace.Service{}).HealthCheckAll(ctx); !errors.Is(err, workspace.ErrInvalid) {
		t.Fatalf("nil store err=%v", err)
	}
}

func TestHealthAdminAndErrors(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "missing"
	store.items[item.ID] = item
	rt := &fakeRuntime{entries: []taiws.RegistryEntry{}}
	svc := testService(store, &fakeAccess{allowed: true, admin: true}).WithRuntime(rt)
	if !svc.IsAdmin(ctx, workspace.Principal{UserID: "u"}) || !svc.IsAdmin(ctx, workspace.Principal{System: true}) {
		t.Fatal("admin check")
	}
	if testService(store, &fakeAccess{}).IsAdmin(ctx, workspace.Principal{UserID: "u"}) {
		t.Fatal("non-admin check")
	}
	store.updateErr = errors.New("health update")
	report, err := svc.HealthCheck(ctx, "cmp_1")
	if err != nil || len(report.Errors) == 0 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	store.updateErr = nil
	store.listErr = errors.New("health list")
	if _, err := svc.HealthCheck(ctx, "cmp_1"); err == nil {
		t.Fatal("expected health list error")
	}
	if _, err := svc.HealthCheckAll(ctx); err == nil {
		t.Fatal("expected health all list error")
	}
	// exercise one worker tick before cancellation
	workerCtx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(5 * time.Millisecond); cancel() }()
	svc.RunHealthWorker(workerCtx, time.Millisecond)
}

func TestAdminPagination(t *testing.T) {
	store := newFakeStore()
	for i := 0; i < 3; i++ {
		store.items[fmt.Sprintf("ws_%d", i)] = &wstypes.Workspace{ID: fmt.Sprintf("ws_%d", i), Name: "n", ComputerID: "cmp_1", Status: wstypes.StatusActive, Listed: true, UserID: "u", UpdatedAt: time.Now()}
	}
	svc := testService(store, &fakeAccess{admin: true})
	page, err := svc.List(context.Background(), workspace.Principal{UserID: "admin"}, wstypes.Filter{Page: 2, PageSize: 1})
	if err != nil || page.Total != 3 || len(page.Data) != 1 || page.Page != 2 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestCascadeGrantRevokeFailureKeepsMetadata(t *testing.T) {
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "remote"
	store.items[item.ID] = item
	access := &fakeAccess{allowed: true, revokeErr: errors.New("revoke failed")}
	svc := testService(store, access).WithRuntime(&fakeRuntime{workspace: &fakeWorkspace{id: "remote"}})
	if _, err := svc.DeleteByComputer(context.Background(), workspace.Principal{UserID: "user_1"}, "cmp_1", wstypes.CascadeOptions{}); err == nil {
		t.Fatal("expected revoke failure")
	}
	if _, ok := store.items[item.ID]; !ok {
		t.Fatal("metadata was deleted despite grant failure")
	}
}

func TestDeleteRuntimeMissingAndUpdateCompensation(t *testing.T) {
	ctx := context.Background()
	p := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	item := baseWorkspace()
	item.RemoteID = "missing"
	store.items[item.ID] = item
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(&fakeRuntime{deleteErr: workspace.ErrRuntimeMissing})
	if err := svc.Delete(ctx, p, item.ID); err != nil {
		t.Fatalf("delete missing runtime: %v", err)
	}
	if _, ok := store.items[item.ID]; ok {
		t.Fatal("metadata not deleted")
	}

	store.items[item.ID] = item
	store.updateErr = errors.New("db update")
	rt := &fakeRuntime{workspace: &fakeWorkspace{id: "missing", meta: taiws.Meta{Name: "old", Owner: "user:user_1"}}}
	svc = testService(store, &fakeAccess{allowed: true}).WithRuntime(rt)
	name := "new"
	if _, err := svc.Update(ctx, p, item.ID, wstypes.UpdateRequest{Name: &name}); err == nil {
		t.Fatal("expected db update error")
	}
	if rt.workspace.(*fakeWorkspace).meta.Name != item.Name {
		t.Fatalf("compensation meta=%+v", rt.workspace.(*fakeWorkspace).meta)
	}
}

func TestCreateIdempotencyRequestHashMismatchOnClaim(t *testing.T) {
	ctx := context.Background()
	p := workspace.Principal{UserID: "user_1"}
	store := newFakeStore()
	rt := &fakeRuntime{createErr: errors.New("boom")}
	svc := testService(store, &fakeAccess{allowed: true}).WithRuntime(rt)
	if _, err := svc.Create(ctx, p, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "key", RequestHash: "hash-a"}); err == nil {
		t.Fatal("expected runtime failure")
	}
	if _, err := svc.Create(ctx, p, wstypes.CreateRequest{Name: "x", ComputerID: "cmp_1"}, workspace.CreateOptions{IdempotencyKey: "key", RequestHash: "hash-b"}); !errors.Is(err, workspace.ErrConflict) {
		t.Fatalf("expected hash conflict, got %v", err)
	}
}

func TestListUseGrantAndNilComputer(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	store.items["ws_1"] = baseWorkspace()
	store.items["ws_2"] = &wstypes.Workspace{ID: "ws_2", Name: "Two", ComputerID: "cmp_1", Status: wstypes.StatusActive, Listed: true, UserID: "other"}
	svc := testService(store, &fakeAccess{allowed: true, ids: []string{"ws_2"}})
	page, err := svc.List(ctx, workspace.Principal{UserID: "user_1"}, wstypes.Filter{})
	if err != nil || page.Total != 2 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	nilComputer := &workspace.Service{}
	if _, err := nilComputer.Check(ctx, workspace.Principal{UserID: "u"}, "id"); err == nil {
		t.Fatal("expected nil store error")
	}
}

func TestComputerPermissionRequired(t *testing.T) {
	store := newFakeStore()
	item := baseWorkspace()
	item.UserID = "user_2"
	store.items[item.ID] = item
	svc := testService(store, &fakeAccess{computerDenied: true})
	if _, err := svc.Get(context.Background(), workspace.Principal{UserID: "user_2"}, item.ID); !errors.Is(err, workspace.ErrForbidden) {
		t.Fatalf("computer permission err=%v", err)
	}
}
