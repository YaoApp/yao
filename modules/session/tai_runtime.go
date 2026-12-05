package session

import (
	"context"
	"fmt"

	"github.com/yaoapp/tai-golang/node"
	taiwstypes "github.com/yaoapp/tai-golang/types"
	yaotai "github.com/yaoapp/yao/tai"
)

// NodeProvider resolves registered Tai nodes.
type NodeProvider interface {
	Node(nodeID string) (taiwstypes.RemoteNode, bool)
}

type registryNodes struct{}

func (registryNodes) Node(nodeID string) (taiwstypes.RemoteNode, bool) {
	if node.Default() == nil {
		return nil, false
	}
	item := node.Get(nodeID)
	return item, item != nil
}

// TaiRuntime adapts the tai-golang node/session APIs.
type TaiRuntime struct {
	Nodes NodeProvider
}

// NewTaiRuntime creates a runtime backed by the SDK node registry.
func NewTaiRuntime() *TaiRuntime { return &TaiRuntime{Nodes: registryNodes{}} }

// NewTaiRuntimeWithProvider creates a runtime with an injected registry.
func NewTaiRuntimeWithProvider(provider NodeProvider) *TaiRuntime {
	return &TaiRuntime{Nodes: provider}
}

func (r *TaiRuntime) node(nodeID string) (taiwstypes.RemoteNode, error) {
	if r == nil || r.Nodes == nil {
		return nil, fmt.Errorf("%w: node provider is not configured", ErrRuntimeUnavailable)
	}
	item, ok := r.Nodes.Node(nodeID)
	if !ok || item == nil || !item.Online() {
		return nil, fmt.Errorf("%w: Tai node %s is offline", ErrRuntimeUnavailable, nodeID)
	}
	return item, nil
}

// OpenSession opens a Tai session.
func (r *TaiRuntime) OpenSession(ctx context.Context, nodeID, sessionID string, req *taiwstypes.SessionRequest, p Principal) (LiveSession, error) {
	// Tai session streams must outlive the HTTP request that opened them.
	ctx = context.WithoutCancel(ctx)
	ctx = yaotai.WithUserIdentity(ctx, p.UserID, p.TeamID)
	item, err := r.node(nodeID)
	if err != nil {
		return nil, err
	}
	sess, err := item.OpenSession(ctx, &taiwstypes.SessionOpenRequest{
		SessionID: sessionID, Request: req, Scopes: taiwstypes.Scope{taiwstypes.SessionAccess},
	})
	if err != nil {
		return nil, err
	}
	return sess, nil
}

// ResumeSession resumes a disconnected Tai session.
func (r *TaiRuntime) ResumeSession(ctx context.Context, nodeID, sessionID string, lastCtrlSeq, lastDataSeq uint64, p Principal) (LiveSession, error) {
	ctx = context.WithoutCancel(ctx)
	ctx = yaotai.WithUserIdentity(ctx, p.UserID, p.TeamID)
	item, err := r.node(nodeID)
	if err != nil {
		return nil, err
	}
	sess, err := item.ResumeSession(ctx, &taiwstypes.ResumeSessionRequest{
		SessionID: sessionID, LastCtrlSeq: lastCtrlSeq, LastDataSeq: lastDataSeq,
		Scopes: taiwstypes.Scope{taiwstypes.SessionAccess},
	})
	if err != nil {
		return nil, err
	}
	return sess, nil
}

// CloseSession is a no-op; live sessions are closed explicitly by the manager.
func (r *TaiRuntime) CloseSession(ctx context.Context, nodeID, sessionID string) error { return nil }
