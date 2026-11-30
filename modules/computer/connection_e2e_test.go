//go:build e2e

package computer_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/yao/config"
	"github.com/yaoapp/yao/modules/computer"
	"github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/openapi/oauth"
)

func TestE2EComputerLifecycle(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)

	result, err := svc.Connect(ctx, types.ConnectRequest{
		Name:       "E2E Local Computer",
		Visibility: types.VisibilityPrivate,
		Scope:      types.ScopeUser,
		UserID:     "user_computer_e2e",
	})
	if err != nil {
		t.Fatalf("connect computer: %v", err)
	}
	if result.ComputerID == "" || result.NodeID == "" || result.NodeToken == "" {
		t.Fatalf("incomplete connect result: %+v", result)
	}
	if result.Computer.Status != types.StatusPending {
		t.Fatalf("status=%s, want pending", result.Computer.Status)
	}
	if _, err := oauth.OAuth.ValidateNodeToken(ctx, result.NodeToken); err != nil {
		t.Fatalf("issued node token invalid: %v", err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), result.ComputerID) })

	got, err := svc.Get(ctx, result.ComputerID)
	if err != nil {
		t.Fatalf("get computer: %v", err)
	}
	if got.NodeID != result.NodeID {
		t.Fatalf("node_id=%s, want %s", got.NodeID, result.NodeID)
	}
	items, err := svc.List(ctx, types.ListFilter{UserID: "user_computer_e2e"})
	if err != nil {
		t.Fatalf("list computers: %v", err)
	}
	if len(items) == 0 {
		t.Fatal("computer list is empty")
	}
	if err := svc.Disconnect(ctx, result.ComputerID); err != nil {
		t.Fatalf("disconnect computer: %v", err)
	}
	got, _ = svc.Get(ctx, result.ComputerID)
	if got.Status != types.StatusDisconnected {
		t.Fatalf("status=%s, want disconnected", got.Status)
	}
	reconnect, err := svc.Reconnect(ctx, result.ComputerID)
	if err != nil {
		t.Fatalf("reconnect computer: %v", err)
	}
	if reconnect.NodeToken == "" || reconnect.Computer.Status != types.StatusPending || reconnect.ComputerID != result.ComputerID {
		t.Fatalf("unexpected reconnect payload: %+v", reconnect)
	}
	got, _ = svc.Get(ctx, result.ComputerID)
	if got.Status != types.StatusPending {
		t.Fatalf("status=%s, want pending", got.Status)
	}
	if _, err := svc.ListRuntimes(ctx, result.ComputerID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("list runtimes: %v", err)
	}
	if _, err := svc.ListContainers(ctx, result.ComputerID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("list containers: %v", err)
	}
	if _, err := svc.ListWorkspaces(ctx, result.ComputerID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("list workspaces: %v", err)
	}
	if err := svc.Delete(ctx, result.ComputerID); err != nil {
		t.Fatalf("delete computer: %v", err)
	}
	if _, err := svc.Get(ctx, result.ComputerID); err == nil {
		t.Fatal("computer still exists after delete")
	}
	if _, err := oauth.OAuth.ValidateNodeToken(ctx, result.NodeToken); err == nil {
		t.Fatal("node token still valid after delete")
	}
}

// TestE2EComputerServiceCRUD exercises the service against the standard E2E
// environment and its real SQLite/PostgreSQL database.
func TestE2EComputerServiceCRUD(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Create(ctx, types.CreateComputerRequest{
		NodeID: "node-service1", Name: "Service E2E", UserID: "user_service_e2e",
		DataDir: "/tmp/service-e2e",
	})
	if err != nil {
		t.Fatalf("create service computer: %v", err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ID) })
	if created.ID[:4] != "cmp-" || created.Status != types.StatusPending {
		t.Fatalf("unexpected created computer: %+v", created)
	}
	if _, err := svc.Get(ctx, created.ID); err != nil {
		t.Fatalf("get service computer: %v", err)
	}
	items, err := svc.List(ctx, types.ListFilter{UserID: "user_service_e2e"})
	if err != nil || len(items) == 0 {
		t.Fatalf("list service computer=%v err=%v", items, err)
	}
	name, visibility := "Service E2E Renamed", types.VisibilityMembers
	updated, err := svc.Update(ctx, created.ID, types.UpdateRequest{Name: &name, Visibility: &visibility})
	if err != nil || updated.Name != name || updated.Visibility != visibility {
		t.Fatalf("update service computer=%+v err=%v", updated, err)
	}
	if err := svc.Disconnect(ctx, created.ID); err != nil {
		t.Fatalf("disconnect service computer: %v", err)
	}
	if _, err := svc.Reconnect(ctx, created.ID); err != nil {
		t.Fatalf("reconnect service computer: %v", err)
	}
	if _, err := svc.ListRuntimes(ctx, created.ID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("service runtimes: %v", err)
	}
	if _, err := svc.ListContainers(ctx, created.ID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("service containers: %v", err)
	}
	if _, err := svc.ListWorkspaces(ctx, created.ID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("service workspaces: %v", err)
	}
	if err := svc.Delete(ctx, created.ID); err != nil {
		t.Fatalf("delete service computer: %v", err)
	}
	if _, err := svc.Get(ctx, created.ID); err == nil {
		t.Fatal("service computer still exists after delete")
	}
}

// TestE2EComputerServiceErrorPaths covers service validation and cancellation
// paths using the standard E2E environment; no custom DB or fake store.
func TestE2EComputerServiceErrorPaths(t *testing.T) {
	_ = testEnvironment(t)
	svc := computer.New().WithTokens(oauth.OAuth)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Create(ctx, types.CreateComputerRequest{NodeID: "n", Name: "n"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("create canceled: %v", err)
	}
	if _, err := svc.Create(context.Background(), types.CreateComputerRequest{}); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("create invalid: %v", err)
	}
	if _, err := svc.Get(context.Background(), ""); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("get empty: %v", err)
	}
	if _, err := svc.Get(context.Background(), "not-found"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	if _, err := svc.List(ctx, types.ListFilter{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("list canceled: %v", err)
	}
	if _, err := svc.Update(context.Background(), "not-found", types.UpdateRequest{Name: stringPtr("x")}); err == nil {
		t.Fatal("update missing should fail")
	}
	bad := "public"
	if _, err := svc.Update(context.Background(), "not-found", types.UpdateRequest{Visibility: &bad}); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("update invalid visibility: %v", err)
	}
	if _, err := svc.Update(ctx, "not-found", types.UpdateRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("update canceled: %v", err)
	}
	for _, req := range []types.ConnectRequest{
		{}, {Name: "x", Visibility: "invalid"}, {Name: "x"},
		{Name: "x", Scope: types.ScopeUser}, {Name: "x", Scope: types.ScopeTeam, UserID: "u"},
	} {
		if _, err := svc.Connect(context.Background(), req); !errors.Is(err, computer.ErrInvalid) {
			t.Fatalf("connect invalid %+v: %v", req, err)
		}
	}
	if _, err := svc.Connect(ctx, types.ConnectRequest{Name: "x", UserID: "u"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("connect canceled: %v", err)
	}
	if err := svc.Delete(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("delete canceled: %v", err)
	}
	if err := svc.Delete(context.Background(), "not-found"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
	if err := svc.Disconnect(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("disconnect canceled: %v", err)
	}
	if _, err := svc.Reconnect(context.Background(), "not-found"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("reconnect missing: %v", err)
	}
	if _, err := svc.ListRuntimes(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("runtimes canceled: %v", err)
	}
	if _, err := svc.ListContainers(context.Background(), "not-found"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("containers missing: %v", err)
	}
	if _, err := svc.ListWorkspaces(context.Background(), "not-found"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("workspaces missing: %v", err)
	}
}

func stringPtr(value string) *string { return &value }

// TestE2EComputerServiceMorePaths uses only the standard E2E environment and
// covers filter, empty-update, and missing-model branches.
func TestE2EComputerServiceMorePaths(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Create(ctx, types.CreateComputerRequest{
		NodeID: "node-service2", Name: "More Paths", UserID: "user_more_paths",
		Scope: types.ScopeUser, Visibility: types.VisibilityPrivate,
	})
	if err != nil {
		t.Fatalf("create more paths: %v", err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ID) })
	if _, err := svc.List(ctx, types.ListFilter{
		Scope: types.ScopeUser, Visibility: types.VisibilityPrivate, Status: types.StatusPending,
		UserID: "user_more_paths", Page: 1, PageSize: 10,
	}); err != nil {
		t.Fatalf("list filtered: %v", err)
	}
	if _, err := svc.List(ctx, types.ListFilter{Page: 1}); err != nil {
		t.Fatalf("list pagination: %v", err)
	}
	if _, err := svc.Update(ctx, created.ID, types.UpdateRequest{}); err != nil {
		t.Fatalf("empty update: %v", err)
	}
	if _, err := svc.ListRuntimes(ctx, "missing"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("runtimes missing: %v", err)
	}
	if _, err := svc.ListWorkspaces(ctx, "missing"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("workspaces missing: %v", err)
	}
	// No-model branch: still the standard environment, only remove the loaded
	// model temporarily; restore immediately afterward.
	saved := model.Models["__yao.computers"]
	delete(model.Models, "__yao.computers")
	if _, err := (&computer.Service{}).Get(ctx, "id"); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("get without model: %v", err)
	}
	model.Models["__yao.computers"] = saved
}

func TestE2EComputerNoTokenService(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Create(ctx, types.CreateComputerRequest{NodeID: "node-notok1", Name: "No Token", UserID: "u"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	saved := oauth.OAuth
	oauth.OAuth = nil
	defer func() { oauth.OAuth = saved }()
	bare := computer.New()
	if _, err := bare.Connect(ctx, types.ConnectRequest{Name: "no-token", UserID: "u"}); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("connect without token: %v", err)
	}
	if err := bare.Delete(ctx, created.ID); err != nil {
		t.Fatalf("delete without token: %v", err)
	}
}

func TestE2EComputerContainerWorkspaceCanceled(t *testing.T) {
	_ = testEnvironment(t)
	svc := computer.New().WithTokens(oauth.OAuth)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.ListContainers(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("containers canceled: %v", err)
	}
	if _, err := svc.ListWorkspaces(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("workspaces canceled: %v", err)
	}
}

func TestE2EComputerNoModel(t *testing.T) {
	_ = testEnvironment(t)
	saved, had := model.Models["__yao.computers"]
	delete(model.Models, "__yao.computers")
	defer func() {
		if had {
			model.Models["__yao.computers"] = saved
		}
	}()
	svc := computer.New()
	ctx := context.Background()
	if _, err := svc.Get(ctx, "id"); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("get no model: %v", err)
	}
	if _, err := svc.List(ctx, types.ListFilter{}); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("list no model: %v", err)
	}
	if _, err := svc.Create(ctx, types.CreateComputerRequest{NodeID: "node-abcdefgh", Name: "x"}); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("create no model: %v", err)
	}
	if _, err := svc.Connect(ctx, types.ConnectRequest{Name: "x", UserID: "u"}); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("connect no model: %v", err)
	}
	if err := svc.Disconnect(ctx, "id"); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("disconnect no model: %v", err)
	}
	if err := svc.Delete(ctx, "id"); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("delete no model: %v", err)
	}
	if _, err := svc.ListRuntimes(ctx, "id"); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("runtimes no model: %v", err)
	}
}

func TestE2EConnectWithLease(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	expiry := time.Now().UTC().Add(time.Hour)
	svc := computer.New().WithTokens(oauth.OAuth)
	result, err := svc.Connect(ctx, types.ConnectRequest{
		Name: "Lease Computer", Visibility: types.VisibilityPrivate,
		Scope: types.ScopeUser, UserID: "user_connect_lease",
		LeaseSource: types.LeaseSourceAdmin, LeaseExpiresAt: &expiry,
	})
	if err != nil {
		t.Fatalf("connect lease: %v", err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), result.ComputerID) })
	got, err := svc.Get(ctx, result.ComputerID)
	if err != nil || got.LeaseSource != types.LeaseSourceAdmin || got.LeaseExpiresAt == nil {
		t.Fatalf("lease result=%+v err=%v", got, err)
	}
}

type fakeTaiNodeProvider struct{}

func (fakeTaiNodeProvider) Node(nodeID string) (types.TaiNode, bool) {
	return types.TaiNode{ID: nodeID, ContainerRuntimes: []types.Runtime{{Name: "docker", Version: "27", Ready: true}}}, true
}
func (fakeTaiNodeProvider) ListWorkspaces(context.Context, string) ([]types.TaiWorkspace, error) {
	return []types.TaiWorkspace{{ID: "ws-1", Name: "Workspace"}}, nil
}

func TestE2ETaiNodeProviderRuntimeAndWorkspace(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth).WithTaiNodeProvider(fakeTaiNodeProvider{})
	result, err := svc.Connect(ctx, types.ConnectRequest{Name: "Tai Provider", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_tai_provider"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), result.ComputerID) })
	runtimes, err := svc.ListRuntimes(ctx, result.ComputerID)
	if err != nil || len(runtimes) != 1 || runtimes[0].Name != "docker" {
		t.Fatalf("runtimes=%+v err=%v", runtimes, err)
	}
	workspaces, err := svc.ListWorkspaces(ctx, result.ComputerID)
	if err != nil || len(workspaces) != 1 || workspaces[0].ID != "ws-1" {
		t.Fatalf("workspaces=%+v err=%v", workspaces, err)
	}
	if _, err := svc.ListContainers(ctx, result.ComputerID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("containers err=%v", err)
	}
}

func TestE2EGetByNodeID(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "By Node", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_by_node"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	got, err := svc.GetByNodeID(ctx, created.NodeID)
	if err != nil || got.ID != created.ComputerID {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if _, err := svc.GetByNodeID(ctx, ""); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("empty err=%v", err)
	}
	if _, err := svc.GetByNodeID(ctx, "missing-node"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("missing err=%v", err)
	}
}

type missingTaiProvider struct{}

func (missingTaiProvider) Node(string) (types.TaiNode, bool) { return types.TaiNode{}, false }
func (missingTaiProvider) ListWorkspaces(context.Context, string) ([]types.TaiWorkspace, error) {
	return nil, errors.New("tai unavailable")
}

func TestE2ETaiNodeProviderErrors(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth).WithTaiNodeProvider(missingTaiProvider{})
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Missing Tai", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_missing_tai"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if _, err := svc.ListRuntimes(ctx, created.ComputerID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("runtimes err=%v", err)
	}
	if _, err := svc.ListWorkspaces(ctx, created.ComputerID); err == nil {
		t.Fatal("expected workspace error")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.ListRuntimes(canceled, created.ComputerID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err=%v", err)
	}
	if _, err := svc.ListWorkspaces(canceled, created.ComputerID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ws err=%v", err)
	}
	if _, err := svc.ListContainers(canceled, created.ComputerID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled containers err=%v", err)
	}
}

type fakeDisconnectProvider struct {
	fakeTaiNodeProvider
	called bool
	err    error
}

func (p *fakeDisconnectProvider) GoAway(context.Context, string, string) error {
	p.called = true
	return p.err
}

func (p *fakeDisconnectProvider) Disconnect(context.Context, string, string) error {
	p.called = true
	return p.err
}

func TestE2EDisconnectTaiNode(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	provider := &fakeDisconnectProvider{}
	svc := computer.New().WithTokens(oauth.OAuth).WithTaiNodeProvider(provider)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Disconnect Tai", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_disconnect_tai"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if err := svc.Disconnect(ctx, created.ComputerID); err != nil {
		t.Fatal(err)
	}
	if !provider.called {
		t.Fatal("GoAway was not called")
	}
	got, _ := svc.Get(ctx, created.ComputerID)
	if got.Status != types.StatusDisconnected {
		t.Fatalf("status=%s", got.Status)
	}
	provider.err = errors.New("disconnect failed")
	second, err := svc.Connect(ctx, types.ConnectRequest{Name: "Disconnect error", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_disconnect_error"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Disconnect(ctx, second.ComputerID); err == nil {
		t.Fatal("expected disconnect error")
	}
	provider.err = nil
	reconnect, err := svc.Reconnect(ctx, created.ComputerID)
	if err != nil {
		t.Fatal(err)
	}
	if reconnect.NodeToken == "" {
		t.Fatal("reconnect did not return a new node token")
	}
	got, _ = svc.Get(ctx, created.ComputerID)
	if got.Status != types.StatusPending {
		t.Fatalf("reconnect status=%s", got.Status)
	}
}

func TestE2EConnectTransportPort(t *testing.T) {
	_ = testEnvironment(t)
	old := config.Conf.Tai.Server.TransportPort
	config.Conf.Tai.Server.TransportPort = 6123
	t.Cleanup(func() { config.Conf.Tai.Server.TransportPort = old })
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(context.Background(), types.ConnectRequest{Name: "Port", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_port"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if created.TransportPort != 6123 {
		t.Fatalf("port=%d", created.TransportPort)
	}
}

func TestE2EReconnectPayloadRotation(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Reconnect Payload", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_reconnect_payload"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if err := svc.Disconnect(ctx, created.ComputerID); err != nil {
		t.Fatal(err)
	}
	result, err := svc.Reconnect(ctx, created.ComputerID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Computer == nil || result.Computer.Status != types.StatusPending || result.AlreadyOnline {
		t.Fatalf("unexpected reconnect result: %+v", result)
	}
	if result.ComputerID != created.ComputerID || result.NodeID != created.NodeID || result.NodeToken == "" || result.NodeToken == created.NodeToken {
		t.Fatalf("unexpected reconnect identity/token: %+v", result)
	}
	if result.Server == "" || result.TransportPort <= 0 || result.ExpiresAt.IsZero() || len(result.Protocols) == 0 {
		t.Fatalf("incomplete reconnect payload: %+v", result)
	}
	if _, err := oauth.OAuth.ValidateNodeToken(ctx, created.NodeToken); err == nil {
		t.Fatal("old node token remained valid after rotation")
	}
	if _, err := oauth.OAuth.ValidateNodeToken(ctx, result.NodeToken); err != nil {
		t.Fatalf("new node token is invalid: %v", err)
	}
	again, err := svc.Reconnect(ctx, created.ComputerID)
	if err != nil {
		t.Fatal(err)
	}
	if again.NodeToken == "" || again.NodeToken == result.NodeToken || again.Computer.Status != types.StatusPending {
		t.Fatalf("unexpected second reconnect: %+v", again)
	}
}

func TestE2EReconnectOnlineIdempotent(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Already Online", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_reconnect_online"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if _, err := svc.CreateOrUpdate(ctx, types.CreateOrUpdateComputerRequest{ID: created.ComputerID, Status: types.StatusOnline}); err != nil {
		t.Fatal(err)
	}
	result, err := svc.Reconnect(ctx, created.ComputerID)
	if err != nil {
		t.Fatal(err)
	}
	if !result.AlreadyOnline || result.NodeToken != "" || result.Computer.Status != types.StatusOnline {
		t.Fatalf("unexpected online reconnect result: %+v", result)
	}
	if _, err := oauth.OAuth.ValidateNodeToken(ctx, created.NodeToken); err != nil {
		t.Fatalf("online reconnect must not rotate the token: %v", err)
	}
}

func TestE2EReconnectCloudUnsupported(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Create(ctx, types.CreateComputerRequest{
		NodeID: "node_cloud_reconnect", Name: "Cloud Reconnect", ProviderType: "cloud", Scope: types.ScopeUser,
		Visibility: types.VisibilityPrivate, Status: types.StatusPending, UserID: "user_reconnect_cloud",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ID) })
	if _, err := svc.Reconnect(ctx, created.ID); !errors.Is(err, computer.ErrNotSupported) {
		t.Fatalf("cloud reconnect err=%v, want ErrNotSupported", err)
	}
}

func TestE2EReconnectTokenFallbackAndErrors(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Reconnect Fallback", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_reconnect_fallback"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if err := svc.RevokeNodeToken(ctx, created.ComputerID); err != nil {
		t.Fatal(err)
	}
	reconnected, err := svc.Reconnect(ctx, created.ComputerID)
	if err != nil {
		t.Fatal(err)
	}
	if reconnected.NodeToken == "" {
		t.Fatal("reconnect did not issue a replacement token")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.Reconnect(canceled, created.ComputerID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled reconnect err=%v", err)
	}
	broken := computer.New().WithTokens(errorTokens{})
	createdBroken, err := broken.Create(ctx, types.CreateComputerRequest{
		NodeID: "node_broken_token", Name: "Broken Token", ProviderType: "local", Scope: types.ScopeUser,
		Visibility: types.VisibilityPrivate, Status: types.StatusPending, UserID: "user_broken_token",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broken.Delete(context.Background(), createdBroken.ID) })
	if _, err := broken.Reconnect(ctx, createdBroken.ID); err == nil {
		t.Fatal("expected token rotation error")
	}
}

func TestE2ETransportLifecycleErrors(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	provider := &fakeDisconnectProvider{}
	svc := computer.New().WithTokens(oauth.OAuth).WithTaiNodeProvider(provider)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Transport Errors", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_transport_errors"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })

	if err := svc.CloseTransport(ctx, created.ComputerID); err != nil {
		t.Fatalf("close transport: %v", err)
	}
	if !provider.called {
		t.Fatal("Tai Disconnect was not called")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := svc.CloseTransport(canceled, created.ComputerID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled close err=%v", err)
	}
	if err := svc.CloseTransport(ctx, "missing"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("missing close err=%v", err)
	}
	if err := svc.RevokeNodeToken(canceled, created.ComputerID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled revoke err=%v", err)
	}
	if err := svc.RevokeNodeToken(ctx, "missing"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("missing revoke err=%v", err)
	}
	if err := svc.DeleteRecord(canceled, created.ComputerID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled delete record err=%v", err)
	}
	if err := svc.DeleteRecord(ctx, "missing"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("missing delete record err=%v", err)
	}

	provider.err = errors.New("transport close failed")
	second, err := svc.Connect(ctx, types.ConnectRequest{Name: "Transport Error Two", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_transport_errors_2"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), second.ComputerID) })
	if err := svc.CloseTransport(ctx, second.ComputerID); err == nil {
		t.Fatal("expected close transport error")
	}
	provider.err = nil
}

func TestE2EDeleteRevokesTokenAndClosesTransport(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	provider := &fakeDisconnectProvider{}
	svc := computer.New().WithTokens(oauth.OAuth).WithTaiNodeProvider(provider)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Delete Lifecycle", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_delete_lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, created.ComputerID); err != nil {
		t.Fatal(err)
	}
	if !provider.called {
		t.Fatal("Delete did not close the Tai transport")
	}
	if _, err := oauth.OAuth.ValidateNodeToken(ctx, created.NodeToken); err == nil {
		t.Fatal("Delete left the node token valid")
	}
	if _, err := svc.Get(ctx, created.ComputerID); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("computer still exists after delete: %v", err)
	}
}

func TestE2EConnectionEndpointHostFallback(t *testing.T) {
	_ = testEnvironment(t)
	oldHost, oldPort := config.Conf.Host, config.Conf.Port
	config.Conf.Host, config.Conf.Port = "0.0.0.0", 6124
	t.Cleanup(func() { config.Conf.Host, config.Conf.Port = oldHost, oldPort })
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(context.Background(), types.ConnectRequest{Name: "Endpoint", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_endpoint"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if created.Server != "http://127.0.0.1:6124" {
		t.Fatalf("server=%q", created.Server)
	}
}

func TestE2ESetVisibility(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Visibility", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_visibility"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	updated, err := svc.SetVisibility(ctx, created.ComputerID, types.VisibilityMembers)
	if err != nil || updated.Visibility != types.VisibilityMembers {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
}

func TestE2EDeleteErrorPaths(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()

	noTai := computer.New().WithTokens(oauth.OAuth)
	plain, err := noTai.Connect(ctx, types.ConnectRequest{Name: "No Tai Delete", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_no_tai_delete"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = noTai.Delete(context.Background(), plain.ComputerID) })
	if err := noTai.CloseTransport(ctx, plain.ComputerID); err != nil {
		t.Fatalf("close without Tai provider: %v", err)
	}

	broken := computer.New().WithTokens(errorTokens{})
	row, err := broken.Create(ctx, types.CreateComputerRequest{
		NodeID: "node_broken_delete", Name: "Broken Delete", ProviderType: "local", Scope: types.ScopeUser,
		Visibility: types.VisibilityPrivate, Status: types.StatusPending, UserID: "user_broken_delete",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := broken.Delete(ctx, row.ID); err == nil {
		t.Fatal("expected node token revoke error")
	}
	if err := broken.DeleteRecord(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}

	provider := &fakeDisconnectProvider{}
	svc := computer.New().WithTokens(oauth.OAuth).WithTaiNodeProvider(provider)
	withProvider, err := svc.Connect(ctx, types.ConnectRequest{Name: "Delete Close Error", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_delete_close_error"})
	if err != nil {
		t.Fatal(err)
	}
	provider.err = errors.New("delete transport failed")
	if err := svc.Delete(ctx, withProvider.ComputerID); err == nil {
		t.Fatal("expected transport close error")
	}
	if err := svc.DeleteRecord(context.Background(), withProvider.ComputerID); err != nil {
		t.Fatal(err)
	}
	provider.err = nil

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := svc.Delete(canceled, "missing"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled delete err=%v", err)
	}
	if err := svc.Delete(ctx, "missing-delete"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("missing delete err=%v", err)
	}
}

func TestE2EDisconnectIdempotent(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Disconnect Idempotent", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_disconnect_idempotent"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if err := svc.Disconnect(ctx, created.ComputerID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Disconnect(ctx, created.ComputerID); err != nil {
		t.Fatalf("second disconnect must be idempotent: %v", err)
	}
	got, err := svc.Get(ctx, created.ComputerID)
	if err != nil || got.Status != types.StatusDisconnected {
		t.Fatalf("status=%+v err=%v", got, err)
	}
}

func TestE2EDisconnectPreservesError(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	provider := &fakeDisconnectProvider{}
	svc := computer.New().WithTokens(oauth.OAuth).WithTaiNodeProvider(provider)
	created, err := svc.Create(ctx, types.CreateComputerRequest{
		NodeID: "node_disconnect_error", Name: "Disconnect Error", ProviderType: "local",
		Scope: types.ScopeUser, Visibility: types.VisibilityPrivate,
		Status: types.StatusError, UserID: "user_disconnect_error_status",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ID) })
	if err := svc.Disconnect(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx, created.ID)
	if err != nil || got.Status != types.StatusError {
		t.Fatalf("status=%+v err=%v", got, err)
	}
	if provider.called {
		t.Fatal("disconnect must not touch the transport of a failed computer")
	}
}

func TestE2EGetByInstanceID(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Create(ctx, types.CreateComputerRequest{
		InstanceID: "inst-get-by-id", NodeID: "node-get-by-instance", Name: "By Instance",
		ProviderType: "cloud", Scope: types.ScopeUser, Visibility: types.VisibilityPrivate,
		Status: types.StatusProvisioning, UserID: "user_by_instance",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ID) })
	got, err := svc.GetByInstanceID(ctx, "inst-get-by-id")
	if err != nil || got.ID != created.ID {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if _, err := svc.GetByInstanceID(ctx, ""); !errors.Is(err, computer.ErrInvalid) {
		t.Fatalf("empty err=%v", err)
	}
	if _, err := svc.GetByInstanceID(ctx, "missing-instance"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("missing err=%v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.GetByInstanceID(canceled, "inst-get-by-id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err=%v", err)
	}
}

func TestE2ERotateNodeToken(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(oauth.OAuth)
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Rotate Token", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_rotate_token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	token, expiresAt, err := svc.RotateNodeToken(ctx, created.ComputerID)
	if err != nil || token == "" || token == created.NodeToken || expiresAt.IsZero() {
		t.Fatalf("token=%q expires=%v err=%v", token, expiresAt, err)
	}
	if _, err := oauth.OAuth.ValidateNodeToken(ctx, created.NodeToken); err == nil {
		t.Fatal("old token remained valid after RotateNodeToken")
	}
	if _, err := oauth.OAuth.ValidateNodeToken(ctx, token); err != nil {
		t.Fatalf("rotated token invalid: %v", err)
	}
	if _, _, err := svc.RotateNodeToken(context.Background(), "missing"); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("missing err=%v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := svc.RotateNodeToken(canceled, created.ComputerID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err=%v", err)
	}
}

type statusCheckProvider struct {
	fakeTaiNodeProvider
	svc    *computer.Service
	status string
}

func (p *statusCheckProvider) GoAway(context.Context, string, string) error { return nil }

func (p *statusCheckProvider) Disconnect(ctx context.Context, nodeID, reason string) error {
	current, err := p.svc.GetByNodeID(ctx, nodeID)
	if err == nil && current != nil {
		p.status = current.Status
	}
	return nil
}

func TestE2EDisconnectPersistsIntentBeforeTransport(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	provider := &statusCheckProvider{}
	svc := computer.New().WithTokens(oauth.OAuth).WithTaiNodeProvider(provider)
	provider.svc = svc
	created, err := svc.Connect(ctx, types.ConnectRequest{Name: "Disconnect Intent", Visibility: types.VisibilityPrivate, Scope: types.ScopeUser, UserID: "user_disconnect_intent"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), created.ComputerID) })
	if err := svc.Disconnect(ctx, created.ComputerID); err != nil {
		t.Fatal(err)
	}
	if provider.status != types.StatusDisconnected {
		t.Fatalf("transport saw status=%q, want disconnected before close", provider.status)
	}
}

func TestE2ERotateNodeTokenError(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	svc := computer.New().WithTokens(errorTokens{})
	created, err := svc.Create(ctx, types.CreateComputerRequest{
		NodeID: "node_rotate_error", Name: "Rotate Error", ProviderType: "local",
		Scope: types.ScopeUser, Visibility: types.VisibilityPrivate,
		Status: types.StatusPending, UserID: "user_rotate_error",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.DeleteRecord(context.Background(), created.ID) })
	if _, _, err := svc.RotateNodeToken(ctx, created.ID); err == nil {
		t.Fatal("expected node token rotation error")
	}
}
