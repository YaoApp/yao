package tai

import (
	"context"
	"errors"
	"testing"

	taiws "github.com/yaoapp/tai-golang/types"
	taiworkspace "github.com/yaoapp/tai-golang/workspace"
	"github.com/yaoapp/yao/modules/workspace"
)

type fakeRemoteNode struct {
	taiws.RemoteNode
	online       bool
	listErr      error
	createErr    error
	openErr      error
	deleteErr    error
	openedBranch string
}

func (f *fakeRemoteNode) Info() *taiws.Node {
	return &taiws.Node{ID: "node", Version: "1", OS: "darwin", Arch: "arm64", CPUCores: 2, MemoryMB: 4, Capabilities: []string{"x"}, Networks: []taiws.NodeNetwork{{Name: "lan"}}}
}
func (f *fakeRemoteNode) Online() bool { return f.online }
func (f *fakeRemoteNode) ListWorkspaces(context.Context, taiws.ListOptions) ([]taiws.RegistryEntry, error) {
	return []taiws.RegistryEntry{{ID: "w", Name: "ws"}}, f.listErr
}
func (f *fakeRemoteNode) CreateWorkspace(context.Context, taiws.Meta) (taiws.Workspace, error) {
	return nil, f.createErr
}
func (f *fakeRemoteNode) OpenWorkspace(_ context.Context, _ string, branches ...string) (taiws.Workspace, error) {
	if len(branches) > 0 {
		f.openedBranch = branches[0]
	}
	return nil, f.openErr
}
func (f *fakeRemoteNode) DeleteWorkspace(context.Context, string) error { return f.deleteErr }

type fakeNodes struct{ node taiws.RemoteNode }

func (f fakeNodes) Node(string) (taiws.RemoteNode, bool) { return f.node, f.node != nil }

func TestWorkspaceRuntimeNode(t *testing.T) {
	if _, err := (&WorkspaceRuntime{}).node("x"); !errors.Is(err, workspace.ErrRuntimeUnavailable) {
		t.Fatalf("nil provider=%v", err)
	}
	rt := NewWorkspaceRuntimeWithProvider(fakeNodes{})
	if _, err := rt.node("x"); !errors.Is(err, workspace.ErrRuntimeUnavailable) {
		t.Fatalf("missing node=%v", err)
	}
	node := &fakeRemoteNode{online: false}
	rt = NewWorkspaceRuntimeWithProvider(fakeNodes{node: node})
	if _, err := rt.node("x"); !errors.Is(err, workspace.ErrRuntimeUnavailable) {
		t.Fatalf("offline=%v", err)
	}
	node.online = true
	if got, err := rt.node("x"); err != nil || got != taiws.RemoteNode(node) {
		t.Fatalf("node=%v err=%v", got, err)
	}
	if NewWorkspaceRuntime() == nil {
		t.Fatal("default runtime")
	}
}

func TestWorkspaceRuntimeOperations(t *testing.T) {
	ctx := context.Background()
	node := &fakeRemoteNode{online: true}
	rt := NewWorkspaceRuntimeWithProvider(fakeNodes{node: node})
	if items, err := rt.List(ctx, "n", taiws.ListOptions{}); err != nil || len(items) != 1 {
		t.Fatalf("list=%v err=%v", items, err)
	}
	if _, err := rt.Create(ctx, "n", taiws.Meta{Name: "w"}); err != nil {
		t.Fatalf("create=%v", err)
	}
	if _, err := rt.Open(ctx, "n", "w", ""); err != nil || node.openedBranch != "main" {
		t.Fatalf("open branch=%q err=%v", node.openedBranch, err)
	}
	if _, err := rt.Open(ctx, "n", "w", "dev"); err != nil || node.openedBranch != "dev" {
		t.Fatalf("open branch=%q err=%v", node.openedBranch, err)
	}
	if err := rt.Delete(ctx, "n", "w"); err != nil {
		t.Fatalf("delete=%v", err)
	}
	// Error propagation + classification.
	node.listErr = errors.New("list")
	if _, err := rt.List(ctx, "n", taiws.ListOptions{}); err == nil {
		t.Fatal("list error")
	}
	node.createErr = errors.New("create")
	if _, err := rt.Create(ctx, "n", taiws.Meta{}); err == nil {
		t.Fatal("create error")
	}
	node.openErr = &taiworkspace.ErrorResponse{Code: "NOT_FOUND"}
	if _, err := rt.Open(ctx, "n", "w", ""); !errors.Is(err, workspace.ErrRuntimeMissing) {
		t.Fatalf("open classification=%v", err)
	}
	node.deleteErr = &taiworkspace.ErrorResponse{Code: "NOT_FOUND"}
	if err := rt.Delete(ctx, "n", "w"); !errors.Is(err, workspace.ErrRuntimeMissing) {
		t.Fatalf("delete classification=%v", err)
	}
	rt.Nodes = nil
	if _, err := rt.List(ctx, "n", taiws.ListOptions{}); err == nil {
		t.Fatal("nil list expected")
	}
}

func TestComputerProviderAndSnapshot(t *testing.T) {
	if _, ok := (ComputerProvider{}).Node("x"); ok {
		t.Fatal("empty registry node")
	}
	if err := (ComputerProvider{}).GoAway(context.Background(), "x", "r"); err != nil {
		t.Fatal(err)
	}
	if err := (ComputerProvider{}).Disconnect(context.Background(), "x", "r"); err != nil {
		t.Fatal(err)
	}
	if _, err := (ComputerProvider{}).ListWorkspaces(context.Background(), "x"); err == nil {
		t.Fatal("list workspaces without node expected")
	}
	if (&Server{}).TransportPort() != 0 || (*Server)(nil).TransportPort() != 0 {
		t.Fatal("transport port nil")
	}
	snap := snapshot(&fakeRemoteNode{online: true})
	if snap.Online != true {
		t.Fatalf("snapshot=%+v", snap)
	}
}

type nilInfoNode struct{ *fakeRemoteNode }

func (n *nilInfoNode) Info() *taiws.Node { return nil }

func TestConversionHelpersAndDiscovery(t *testing.T) {
	snap := &Node{ID: "n", Version: "1", OS: "darwin", Arch: "arm64", CPUCores: 4, MemoryMB: 8, DiskFreeMB: 9,
		Capabilities: []string{"cap"}, ContainerRuntimes: []Runtime{{Name: "docker", Version: "27"}},
		GPUs: []GPU{{Name: "gpu", VRAMMB: 1, Driver: "d"}}, Networks: []Network{{ID: "n1", Name: "lan", Kind: "lan", Family: "ipv4", Address: "1.2.3.4", PrefixLength: 24, Primary: true}}}
	cn := computerNodeFromSnapshot(snap)
	if cn.ID != "n" || len(cn.ContainerRuntimes) != 1 || len(cn.GPUs) != 1 || len(cn.Networks) != 1 || cn.Capabilities[0] != "cap" {
		t.Fatalf("computer node=%+v", cn)
	}
	ws := computerWorkspacesFromEntries([]taiws.RegistryEntry{{ID: "w", Name: "workspace"}})
	if len(ws) != 1 || ws[0].ID != "w" {
		t.Fatalf("workspaces=%+v", ws)
	}
	if transportPort("127.0.0.1:6099") != 6099 || transportPort("bad") != 0 {
		t.Fatal("transport port")
	}
	if snapshot(&nilInfoNode{&fakeRemoteNode{online: true}}).ID != "" {
		t.Fatal("nil info snapshot")
	}
	// WellKnownInfo uses the active server + port.
	old := active.Swap(&Server{port: 6099})
	defer active.Store(old)
	info := WellKnownInfo()
	if info == nil || info.TransportPort != 6099 || len(info.Protocols) == 0 {
		t.Fatalf("wellknown=%+v", info)
	}
	active.Store(nil)
	if WellKnownInfo() != nil {
		t.Fatal("inactive wellknown")
	}
	active.Store(&Server{port: 0})
	if WellKnownInfo() != nil {
		t.Fatal("zero-port wellknown")
	}
}

func TestClassifyWorkspaceErrorOtherCode(t *testing.T) {
	err := classifyWorkspaceError(&taiworkspace.ErrorResponse{Code: "OTHER"})
	if err == nil || errors.Is(err, workspace.ErrRuntimeMissing) {
		t.Fatalf("other code=%v", err)
	}
}

func TestRegistryWorkspaceNodesEmpty(t *testing.T) {
	if _, ok := (registryWorkspaceNodes{}).Node("missing"); ok {
		t.Fatal("expected empty registry")
	}
}
