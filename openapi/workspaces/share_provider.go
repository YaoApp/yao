package workspaces

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"path"
	"strings"

	"github.com/yaoapp/yao/modules/share"
	workspace "github.com/yaoapp/yao/modules/workspace"
)

const workspaceFileResource = "workspace_file"

// ShareFileStore stores the immutable share copy owned by a Workspace provider.
// It is implemented in the OpenAPI composition layer so the domain module does
// not depend on attachment/storage backends.
type ShareFileStore interface {
	Put(ctx context.Context, shareID, filename, contentType string, r io.Reader) (string, error)
	Open(ctx context.Context, ref string) (io.ReadCloser, string, error)
	Delete(ctx context.Context, ref string) error
	Cleanup(ctx context.Context, shareID string) error
}

type workspaceShareProvider struct {
	service *workspace.Service
	files   ShareFileStore
}

// NewWorkspaceShareProvider creates the workspace_file share provider.
func NewWorkspaceShareProvider(service *workspace.Service, files ShareFileStore) share.Provider {
	return &workspaceShareProvider{service: service, files: files}
}

func (p *workspaceShareProvider) Type() string { return workspaceFileResource }

func (p *workspaceShareProvider) Authorize(ctx context.Context, principal share.Principal, resource share.Resource) error {
	if resource.Type != workspaceFileResource || resource.ID == "" {
		return share.ErrInvalid
	}
	pPrincipal := workspace.Principal{UserID: principal.UserID, TeamID: principal.TeamID}
	if _, err := p.service.Check(ctx, pPrincipal, resource.ID, "read", "use"); err != nil {
		return err
	}
	if _, err := p.service.Check(ctx, pPrincipal, resource.ID, "share"); err != nil {
		return err
	}
	return nil
}

func (p *workspaceShareProvider) Create(ctx context.Context, shareID string, req share.CreateRequest) (string, map[string]any, error) {
	branch, filePath, err := parseWorkspaceShareRef(req.Resource.Ref)
	if err != nil {
		return "", nil, err
	}
	handle, err := p.service.Open(ctx, workspace.Principal{UserID: req.Principal.UserID, TeamID: req.Principal.TeamID}, req.Resource.ID, workspace.OpenOptions{Branch: branch, Mode: workspace.AccessRead})
	if err != nil {
		return "", nil, err
	}
	defer handle.Close()
	info, err := fs.Stat(handle, filePath)
	if err != nil {
		return "", nil, err
	}
	if info.IsDir() {
		return "", nil, fmt.Errorf("%w: path is a directory", share.ErrInvalid)
	}
	reader, err := handle.Open(filePath)
	if err != nil {
		return "", nil, err
	}
	defer reader.Close()
	contentType := mime.TypeByExtension(path.Ext(info.Name()))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	ref, err := p.files.Put(ctx, shareID, info.Name(), contentType, reader)
	if err != nil {
		return "", nil, err
	}
	return ref, map[string]any{
		"filename": info.Name(), "content_type": contentType, "size": info.Size(),
	}, nil
}

func (p *workspaceShareProvider) Open(ctx context.Context, item *share.Share) (io.ReadCloser, share.ContentInfo, error) {
	info := share.ContentInfo{}
	if item.Metadata != nil {
		info.Filename = fmt.Sprint(item.Metadata["filename"])
		info.ContentType = fmt.Sprint(item.Metadata["content_type"])
		if size, ok := item.Metadata["size"].(float64); ok {
			info.Size = int64(size)
		}
	}
	reader, contentType, err := p.files.Open(ctx, item.ProviderRef)
	if err != nil {
		return nil, info, err
	}
	if info.ContentType == "" {
		info.ContentType = contentType
	}
	if info.Filename == "" {
		info.Filename = path.Base(item.ProviderRef)
	}
	return reader, info, nil
}

func (p *workspaceShareProvider) Delete(ctx context.Context, item *share.Share) error {
	if item.ProviderRef == "" {
		return nil
	}
	return p.files.Delete(ctx, item.ProviderRef)
}

func (p *workspaceShareProvider) Cleanup(ctx context.Context, shareID string) error {
	return p.files.Cleanup(ctx, shareID)
}

func parseWorkspaceShareRef(ref string) (branch, filePath string, err error) {
	ref = strings.TrimSpace(ref)
	branch, filePath, ok := strings.Cut(ref, ":")
	if !ok {
		branch, filePath = "main", ref
	}
	if branch == "" {
		branch = "main"
	}
	filePath = path.Clean(strings.ReplaceAll(filePath, "\\", "/"))
	if filePath == "." || strings.HasPrefix(filePath, "../") || strings.HasPrefix(filePath, "/") {
		return "", "", fmt.Errorf("%w: invalid file path", share.ErrInvalid)
	}
	return branch, filePath, nil
}
