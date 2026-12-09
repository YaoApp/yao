package tai

import (
	"context"
	"errors"
	"fmt"

	"github.com/yaoapp/tai-golang/node"
	taiws "github.com/yaoapp/tai-golang/types"
	taiworkspace "github.com/yaoapp/tai-golang/workspace"
	workspace "github.com/yaoapp/yao/modules/workspace"
)

// WorkspaceNodeProvider resolves a live tai-golang RemoteNode by ID.
type WorkspaceNodeProvider interface {
	Node(nodeID string) (taiws.RemoteNode, bool)
}

type registryWorkspaceNodes struct{}

func (registryWorkspaceNodes) Node(nodeID string) (taiws.RemoteNode, bool) {
	if node.Default() == nil {
		return nil, false
	}
	item := node.Get(nodeID)
	return item, item != nil
}

// WorkspaceRuntime implements workspace.Runtime using the tai-golang registry.
type WorkspaceRuntime struct {
	Nodes WorkspaceNodeProvider
}

// NewWorkspaceRuntime creates a Runtime backed by the Tai node registry.
func NewWorkspaceRuntime() *WorkspaceRuntime {
	return &WorkspaceRuntime{Nodes: registryWorkspaceNodes{}}
}

// NewWorkspaceRuntimeWithProvider creates a Runtime with an injected node provider.
func NewWorkspaceRuntimeWithProvider(provider WorkspaceNodeProvider) *WorkspaceRuntime {
	return &WorkspaceRuntime{Nodes: provider}
}

func (r *WorkspaceRuntime) node(nodeID string) (taiws.RemoteNode, error) {
	return resolveWorkspaceNode(r, nodeID)
}

func resolveWorkspaceNode(r *WorkspaceRuntime, nodeID string) (taiws.RemoteNode, error) {
	if r == nil || r.Nodes == nil {
		return nil, fmt.Errorf("%w: Tai node provider is not configured", workspace.ErrRuntimeUnavailable)
	}
	item, ok := r.Nodes.Node(nodeID)
	if !ok || item == nil || !item.Online() {
		return nil, fmt.Errorf("%w: Tai node %s is offline", workspace.ErrRuntimeUnavailable, nodeID)
	}
	return item, nil
}

// List lists runtime workspaces for a node.
func (r *WorkspaceRuntime) List(ctx context.Context, nodeID string, opts taiws.ListOptions) ([]taiws.RegistryEntry, error) {
	item, err := r.node(nodeID)
	if err != nil {
		return nil, err
	}
	return item.ListWorkspaces(ctx, opts)
}

// Create creates a runtime workspace.
func (r *WorkspaceRuntime) Create(ctx context.Context, nodeID string, meta taiws.Meta) (taiws.Workspace, error) {
	item, err := r.node(nodeID)
	if err != nil {
		return nil, err
	}
	return item.CreateWorkspace(ctx, meta)
}

// Open opens a runtime workspace, defaulting to main.
func (r *WorkspaceRuntime) Open(ctx context.Context, nodeID, workspaceID, branch string) (taiws.Workspace, error) {
	item, err := r.node(nodeID)
	if err != nil {
		return nil, err
	}
	if branch == "" {
		branch = "main"
	}
	opened, err := item.OpenWorkspace(ctx, workspaceID, branch)
	if err != nil {
		return nil, classifyWorkspaceError(err)
	}
	return opened, nil
}

// Delete deletes a runtime workspace.
func (r *WorkspaceRuntime) Delete(ctx context.Context, nodeID, workspaceID string) error {
	item, err := r.node(nodeID)
	if err != nil {
		return err
	}
	if err := item.DeleteWorkspace(ctx, workspaceID); err != nil {
		return classifyWorkspaceError(err)
	}
	return nil
}

func classifyWorkspaceError(err error) error {
	var response *taiworkspace.ErrorResponse
	if errors.As(err, &response) && response.Code == "NOT_FOUND" {
		return fmt.Errorf("%w: %v", workspace.ErrRuntimeMissing, err)
	}
	return err
}
