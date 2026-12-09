package workspaces

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaoapp/yao/config"
)

type localShareFileStore struct {
	root string
}

// NewLocalShareFileStore creates the workspace share copy store.
func NewLocalShareFileStore(root string) ShareFileStore {
	if root == "" {
		root = filepath.Join(config.Conf.DataRoot, "workspace-shares")
	}
	return &localShareFileStore{root: root}
}

func (s *localShareFileStore) Put(ctx context.Context, shareID, filename, contentType string, r io.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if shareID == "" || filename == "" {
		return "", fmt.Errorf("share id and filename are required")
	}
	filename = filepath.Base(filename)
	if filename == "." || filename == string(filepath.Separator) {
		return "", fmt.Errorf("invalid filename")
	}
	dir := filepath.Join(s.root, filepath.Base(shareID))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	target := filepath.Join(dir, filename)
	file, err := os.Create(target)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(file, r); err != nil {
		_ = file.Close()
		_ = os.Remove(target)
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return filepath.ToSlash(filepath.Join(filepath.Base(shareID), filename)), nil
}

func (s *localShareFileStore) Open(ctx context.Context, ref string) (io.ReadCloser, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	target, err := s.safePath(ref)
	if err != nil {
		return nil, "", err
	}
	file, err := os.Open(target)
	if err != nil {
		return nil, "", err
	}
	return file, "", nil
}

func (s *localShareFileStore) Delete(ctx context.Context, ref string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := s.safePath(ref)
	if err != nil {
		return err
	}
	return os.Remove(target)
}

func (s *localShareFileStore) Cleanup(ctx context.Context, shareID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if shareID == "" || strings.Contains(shareID, "..") || strings.ContainsAny(shareID, `/\`) {
		return fmt.Errorf("invalid share id")
	}
	return os.RemoveAll(filepath.Join(s.root, filepath.Base(shareID)))
}

func (s *localShareFileStore) safePath(ref string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(ref))
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", fmt.Errorf("invalid share path")
	}
	target := filepath.Join(s.root, clean)
	rel, err := filepath.Rel(s.root, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("invalid share path")
	}
	return target, nil
}
