package workspace

import (
	"context"

	taiws "github.com/yaoapp/tai-golang/types"
	"github.com/yaoapp/yao/modules/workspace/types"
)

// AccessMode declares whether a handle will be used for reads or writes.
type AccessMode string

const (
	// AccessRead opens a handle for read-only consumers.
	AccessRead AccessMode = "read"
	// AccessWrite opens a handle for write consumers.
	AccessWrite AccessMode = "write"
)

// OpenOptions controls runtime workspace opening.
type OpenOptions struct {
	Branch string
	Mode   AccessMode
}

// Handle embeds the Tai workspace so callers can pass it directly to fs
// helpers, while retaining Yao metadata.
type Handle struct {
	taiws.Workspace
	Info *types.Workspace
}

// FSProvider is the narrow WorkspaceFS provider used by non-HTTP modules.
type FSProvider interface {
	Open(ctx context.Context, p Principal, workspaceID string, opts OpenOptions) (*Handle, error)
}

// SystemFSProvider opens a handle for trusted in-process consumers.
type SystemFSProvider interface {
	OpenSystem(ctx context.Context, workspaceID string, opts OpenOptions) (*Handle, error)
}
