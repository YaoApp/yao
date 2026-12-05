package openapi

import (
	"context"

	"github.com/yaoapp/yao/modules/session"
	"github.com/yaoapp/yao/modules/workspace"
	opensessions "github.com/yaoapp/yao/openapi/sessions"
)

type sessionBranches struct{ service *workspace.Service }

func (s sessionBranches) List(ctx context.Context, p session.Principal, workspaceID string) ([]opensessions.BranchDTO, error) {
	handle, err := s.service.Open(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID, System: p.IsAdmin}, workspaceID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessRead})
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	items, err := handle.ListBranches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]opensessions.BranchDTO, 0, len(items))
	for _, item := range items {
		out = append(out, opensessions.BranchDTO{Name: item.Name, Head: item.Head, Meta: item.Meta})
	}
	return out, nil
}

func (s sessionBranches) Get(ctx context.Context, p session.Principal, workspaceID, name string) (*opensessions.BranchDTO, error) {
	handle, err := s.service.Open(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID, System: p.IsAdmin}, workspaceID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessRead})
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	branch, err := handle.GetBranch(ctx, name)
	if err != nil {
		return nil, err
	}
	head, _ := branch.Head(ctx)
	headID := ""
	if head != nil {
		headID = head.ID
	}
	return &opensessions.BranchDTO{Name: branch.Name(), Head: headID, Meta: branch.Meta()}, nil
}

func (s sessionBranches) Delete(ctx context.Context, p session.Principal, workspaceID, name string) error {
	handle, err := s.service.Open(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID, System: p.IsAdmin}, workspaceID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessWrite})
	if err != nil {
		return err
	}
	defer handle.Close()
	return handle.DeleteBranch(ctx, name)
}

func (s sessionBranches) Create(ctx context.Context, p session.Principal, workspaceID, name, from string) error {
	handle, err := s.service.Open(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID, System: p.IsAdmin}, workspaceID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessWrite})
	if err != nil {
		return err
	}
	defer handle.Close()
	_, err = handle.CreateBranch(ctx, name, from, nil)
	return err
}
