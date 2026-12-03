package approval

import (
	"context"
	"fmt"
	"strings"

	"github.com/yaoapp/yao/modules/grant"
	commontypes "github.com/yaoapp/yao/modules/types"
	workspace "github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
)

const TargetTypeWorkspace = "workspace"

const (
	WorkspaceVisibilityTeam    = "team"
	WorkspaceVisibilityMembers = "members"
)

// WorkspaceReader is the Workspace capability required by approval.
type WorkspaceReader interface {
	Get(ctx context.Context, p workspace.Principal, id string) (*wstypes.Workspace, error)
	Check(ctx context.Context, p workspace.Principal, id string, permissions ...string) (*wstypes.Workspace, error)
	Update(ctx context.Context, p workspace.Principal, id string, req wstypes.UpdateRequest) (*wstypes.Workspace, error)
	IsAdmin(ctx context.Context, p workspace.Principal) bool
}

type workspaceTarget struct {
	workspace *wstypes.Workspace
}

//go:noinline
func (t *workspaceTarget) Type() string { return TargetTypeWorkspace }

//go:noinline
func (t *workspaceTarget) ID() string { return t.workspace.ID }

//go:noinline
func (t *workspaceTarget) Name() string   { return t.workspace.Name }
func (t *workspaceTarget) TeamID() string { return t.workspace.TeamID }

//go:noinline
func (t *workspaceTarget) OwnerID() string { return t.workspace.UserID }

// WorkspaceTargetAdapter adapts Workspace sharing to approval.
type WorkspaceTargetAdapter struct {
	workspaces WorkspaceReader
	teams      TeamDirectory
	grants     GrantWriter
}

// NewWorkspaceTargetAdapter creates the workspace target adapter.
func NewWorkspaceTargetAdapter(workspaces WorkspaceReader, teams TeamDirectory, grants GrantWriter) *WorkspaceTargetAdapter {
	return &WorkspaceTargetAdapter{workspaces: workspaces, teams: teams, grants: grants}
}

func (a *WorkspaceTargetAdapter) Type() string { return TargetTypeWorkspace }

func (a *WorkspaceTargetAdapter) Get(ctx context.Context, id string) (Target, error) {
	item, err := a.workspaces.Get(ctx, workspace.Principal{System: true}, id)
	if err != nil || item == nil {
		return nil, fmt.Errorf("%w: %v", ErrWorkspaceNotFound, err)
	}
	return &workspaceTarget{workspace: item}, nil
}

func (a *WorkspaceTargetAdapter) Name(ctx context.Context, target Target) (string, error) {
	item, ok := target.(*workspaceTarget)
	if !ok || item.workspace == nil {
		return "", ErrWorkspaceNotFound
	}
	return item.workspace.Name, nil
}

func (a *WorkspaceTargetAdapter) AuthorizeCreate(ctx context.Context, actor Actor, target Target) error {
	item, ok := target.(*workspaceTarget)
	if !ok || item.workspace == nil {
		return ErrWorkspaceNotFound
	}
	_, err := a.workspaces.Check(ctx, workspace.Principal{UserID: actor.UserID, TeamID: actor.TeamID}, item.workspace.ID, "manage")
	return err
}

func (a *WorkspaceTargetAdapter) AutoApprove(ctx context.Context, actor Actor, target Target) (bool, error) {
	item, ok := target.(*workspaceTarget)
	if !ok || item.workspace == nil {
		return false, ErrWorkspaceNotFound
	}
	// Owner still goes through the approval flow.
	if item.workspace.UserID == actor.UserID {
		return false, nil
	}
	p := workspace.Principal{UserID: actor.UserID, TeamID: actor.TeamID}
	if a.workspaces.IsAdmin(ctx, p) {
		return true, nil
	}
	if _, err := a.workspaces.Check(ctx, p, item.workspace.ID, "manage"); err == nil {
		return true, nil
	}
	return false, nil
}

type workspaceSharePayload struct {
	Visibility string                 `json:"visibility"`
	Members    []workspaceShareMember `json:"members"`
	Reason     string                 `json:"reason"`
}

type workspaceShareMember struct {
	SubjectType string `json:"subject_type"`
	SubjectID   string `json:"subject_id"`
	Role        string `json:"role"`
}

func (a *WorkspaceTargetAdapter) ValidateSharePayload(ctx context.Context, actor Actor, target Target, raw map[string]any) (map[string]any, error) {
	item, ok := target.(*workspaceTarget)
	if !ok || item.workspace == nil {
		return nil, ErrWorkspaceNotFound
	}
	var payload workspaceSharePayload
	if err := decodeJSON(raw, &payload); err != nil {
		return nil, fmt.Errorf("%w: invalid payload: %v", ErrPayloadInvalid, err)
	}
	payload.Visibility = strings.TrimSpace(payload.Visibility)
	if payload.Visibility != WorkspaceVisibilityTeam && payload.Visibility != WorkspaceVisibilityMembers {
		return nil, fmt.Errorf("%w: visibility must be team or members", ErrPayloadInvalid)
	}
	if len([]rune(payload.Reason)) > 500 {
		return nil, fmt.Errorf("%w: reason is too long", ErrPayloadInvalid)
	}
	if payload.Visibility == WorkspaceVisibilityTeam {
		if strings.TrimSpace(item.workspace.TeamID) == "" {
			return nil, fmt.Errorf("%w: workspace has no team", ErrTeamRequired)
		}
		return map[string]any{"visibility": WorkspaceVisibilityTeam, "members": []any{}, "reason": payload.Reason}, nil
	}
	if len(payload.Members) == 0 {
		return nil, fmt.Errorf("%w: members are required", ErrPayloadInvalid)
	}
	if len(payload.Members) > 100 {
		return nil, fmt.Errorf("%w: too many members", ErrPayloadInvalid)
	}
	seen := map[string]bool{}
	members := make([]map[string]any, 0, len(payload.Members))
	for _, member := range payload.Members {
		subjectType := strings.TrimSpace(member.SubjectType)
		subjectID := strings.TrimSpace(member.SubjectID)
		role := strings.TrimSpace(member.Role)
		if subjectType != "user" || subjectID == "" {
			return nil, fmt.Errorf("%w: invalid member subject", ErrPayloadInvalid)
		}
		if role != "viewer" && role != "editor" && role != "admin" {
			return nil, fmt.Errorf("%w: invalid role %s", ErrPayloadInvalid, role)
		}
		if subjectID == actor.UserID {
			return nil, fmt.Errorf("%w: requester cannot be a member", ErrPayloadInvalid)
		}
		if strings.TrimSpace(item.workspace.TeamID) == "" {
			return nil, fmt.Errorf("%w: workspace has no team", ErrTeamRequired)
		}
		if a.teams == nil {
			return nil, fmt.Errorf("%w: team directory is not configured", ErrTeamRequired)
		}
		ok, err := a.teams.IsTeamMember(ctx, item.workspace.TeamID, subjectID)
		if err != nil || !ok {
			return nil, fmt.Errorf("%w: member %s is not an active team member", ErrPayloadInvalid, subjectID)
		}
		if seen[subjectID] {
			continue
		}
		seen[subjectID] = true
		members = append(members, map[string]any{
			"subject_type": "user", "subject_id": subjectID, "role": role,
		})
	}
	return map[string]any{"visibility": WorkspaceVisibilityMembers, "members": members, "reason": payload.Reason}, nil
}

func workspaceRolePermissions(role string) []string {
	switch role {
	case "viewer":
		return []string{"read", "use"}
	case "editor":
		return []string{"read", "use", "write"}
	case "admin":
		return []string{"read", "use", "write", "manage"}
	default:
		return nil
	}
}

type workspaceGrantReplacer interface {
	List(ctx context.Context, filter grant.Filter) (commontypes.Page[grant.Grant], error)
	Revoke(ctx context.Context, id, actorID, reason string) (*grant.Grant, error)
}

func (a *WorkspaceTargetAdapter) FinalizeShare(ctx context.Context, task *ApprovalRequest, target Target, grants GrantWriter) (*FinalizeResult, error) {
	item, ok := target.(*workspaceTarget)
	if !ok || item.workspace == nil {
		return nil, ErrWorkspaceNotFound
	}
	state := map[string]any{"previous_visibility": item.workspace.Visibility, "visibility_changed": false}
	changes := []grant.Change{}
	revoked := []grant.Grant{}
	replacer, canReplace := grants.(workspaceGrantReplacer)
	if canReplace {
		page, err := replacer.List(ctx, grant.Filter{
			ResourceType: grant.ResourceWorkspace, ResourceID: item.workspace.ID,
			Status: grant.StatusActive, Pagination: commontypes.Pagination{Page: 1, PageSize: 1000},
		})
		if err != nil {
			return nil, err
		}
		for _, old := range page.Data {
			if old.SubjectType == grant.SubjectUser && old.SubjectID == item.workspace.UserID {
				continue
			}
			if _, err := replacer.Revoke(ctx, old.ID, task.RequestedBy, "workspace approval replaces grants"); err != nil {
				return nil, err
			}
			revoked = append(revoked, old)
		}
		state["revoked"] = revoked
	}
	desired := workspaceDesiredGrants(task.Payload, item.workspace)
	for _, spec := range desired {
		change, err := grants.EnsureActive(ctx, grant.GrantInput{
			ResourceType: grant.ResourceWorkspace, ResourceID: item.workspace.ID,
			SubjectType: spec.SubjectType, SubjectID: spec.SubjectID, Permissions: spec.Permissions,
			ApprovalRequestID: task.ID, GrantedBy: task.RequestedBy,
			Metadata: map[string]any{"approval_id": task.ID},
		})
		if err != nil {
			rollbackWorkspaceFinalize(ctx, grants, changes, replacer, revoked, item, false)
			return nil, err
		}
		changes = append(changes, change)
	}
	shared := wstypes.VisibilityShared
	if _, err := a.workspaces.Update(ctx, workspace.Principal{System: true}, item.workspace.ID, wstypes.UpdateRequest{Visibility: &shared}); err != nil {
		rollbackWorkspaceFinalize(ctx, grants, changes, replacer, revoked, item, false)
		return nil, err
	}
	state["visibility_changed"] = item.workspace.Visibility != wstypes.VisibilityShared
	return &FinalizeResult{Changes: changes, State: state}, nil
}

func (a *WorkspaceTargetAdapter) RollbackShare(ctx context.Context, task *ApprovalRequest, target Target, result *FinalizeResult) error {
	if result == nil {
		return nil
	}
	item, ok := target.(*workspaceTarget)
	if !ok || item.workspace == nil {
		return ErrWorkspaceNotFound
	}
	for i := len(result.Changes) - 1; i >= 0; i-- {
		if err := a.grants.Rollback(ctx, result.Changes[i]); err != nil {
			return fmt.Errorf("%w: %v", ErrRollbackFailed, err)
		}
	}
	revoked, _ := result.State["revoked"].([]grant.Grant)
	for _, old := range revoked {
		_, _ = a.grants.EnsureActive(ctx, grant.GrantInput{
			ResourceType: grant.ResourceWorkspace, ResourceID: item.workspace.ID,
			SubjectType: old.SubjectType, SubjectID: old.SubjectID, Permissions: old.Permissions,
			ApprovalRequestID: old.ApprovalRequestID, GrantedBy: old.GrantedBy, ExpiresAt: old.ExpiresAt,
			Metadata: old.Metadata,
		})
	}
	if changed, _ := result.State["visibility_changed"].(bool); changed {
		previous, _ := result.State["previous_visibility"].(string)
		if previous != "" {
			if _, err := a.workspaces.Update(ctx, workspace.Principal{System: true}, item.workspace.ID, wstypes.UpdateRequest{Visibility: &previous}); err != nil {
				return fmt.Errorf("%w: %v", ErrRollbackFailed, err)
			}
		}
	}
	return nil
}

type workspaceGrantSpec struct {
	SubjectType string
	SubjectID   string
	Permissions []string
}

func workspaceDesiredGrants(payload map[string]any, item *wstypes.Workspace) []workspaceGrantSpec {
	var value workspaceSharePayload
	if err := decodeJSON(payload, &value); err != nil {
		return nil
	}
	if value.Visibility == WorkspaceVisibilityTeam {
		if strings.TrimSpace(item.TeamID) == "" {
			return nil
		}
		return []workspaceGrantSpec{{SubjectType: grant.SubjectTeam, SubjectID: item.TeamID, Permissions: []string{"read", "use"}}}
	}
	out := make([]workspaceGrantSpec, 0, len(value.Members))
	for _, member := range value.Members {
		permissions := workspaceRolePermissions(member.Role)
		if len(permissions) == 0 {
			continue
		}
		out = append(out, workspaceGrantSpec{SubjectType: grant.SubjectUser, SubjectID: member.SubjectID, Permissions: permissions})
	}
	return out
}

func rollbackWorkspaceFinalize(ctx context.Context, grants GrantWriter, changes []grant.Change, replacer workspaceGrantReplacer, revoked []grant.Grant, item *workspaceTarget, restoreVisibility bool) {
	for i := len(changes) - 1; i >= 0; i-- {
		_ = grants.Rollback(ctx, changes[i])
	}
	getter, _ := grants.(interface {
		EnsureActive(context.Context, grant.GrantInput) (grant.Change, error)
	})
	if getter != nil && replacer != nil {
		for _, old := range revoked {
			_, _ = getter.EnsureActive(ctx, grant.GrantInput{
				ResourceType: grant.ResourceWorkspace, ResourceID: item.workspace.ID,
				SubjectType: old.SubjectType, SubjectID: old.SubjectID, Permissions: old.Permissions,
				ApprovalRequestID: old.ApprovalRequestID, GrantedBy: old.GrantedBy, ExpiresAt: old.ExpiresAt,
				Metadata: old.Metadata,
			})
		}
	}
}
