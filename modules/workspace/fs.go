package workspace

import (
	"context"
	"errors"
	"io/fs"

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

// ReadDir exposes the Tai workspace ReadDir capability through io/fs.
//
// tai-golang.Workspace embeds fs.FS, which only promotes Open. The concrete
// remote workspace implements fs.ReadDirFS, but without this method callers
// using fs.ReadDir(handle, name) fall back to handle.Open and receive
// "readdir <name>: not implemented".
func (h *Handle) ReadDir(name string) ([]fs.DirEntry, error) {
	if h == nil || h.Workspace == nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: errors.New("workspace is not open")}
	}
	reader, ok := h.Workspace.(fs.ReadDirFS)
	if !ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: errors.New("not implemented")}
	}
	return reader.ReadDir(name)
}

// FSProvider is the narrow WorkspaceFS provider used by non-HTTP modules.
type FSProvider interface {
	Open(ctx context.Context, p Principal, workspaceID string, opts OpenOptions) (*Handle, error)
}

// SystemFSProvider opens a handle for trusted in-process consumers.
type SystemFSProvider interface {
	OpenSystem(ctx context.Context, workspaceID string, opts OpenOptions) (*Handle, error)
}
