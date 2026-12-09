package approval

import (
	"context"
	"errors"
	"testing"

	"github.com/yaoapp/yao/modules/grant"
	commontypes "github.com/yaoapp/yao/modules/types"
	workspace "github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
)

type fakeWorkspaceReader struct {
	item      *wstypes.Workspace
	canManage bool
	admin     bool
	updated   bool
}

func (f *fakeWorkspaceReader) Get(context.Context, workspace.Principal, string) (*wstypes.Workspace, error) {
	if f.item == nil {
		return nil, errors.New("not found")
	}
	return f.item, nil
}
func (f *fakeWorkspaceReader) Check(_ context.Context, _ workspace.Principal, _ string, _ ...string) (*wstypes.Workspace, error) {
	if f.canManage || f.admin {
		return f.item, nil
	}
	return nil, workspace.ErrForbidden
}
func (f *fakeWorkspaceReader) Update(_ context.Context, _ workspace.Principal, _ string, req wstypes.UpdateRequest) (*wstypes.Workspace, error) {
	f.updated = true
	if req.Visibility != nil {
		f.item.Visibility = *req.Visibility
	}
	return f.item, nil
}
func (f *fakeWorkspaceReader) IsAdmin(context.Context, workspace.Principal) bool { return f.admin }

type fakeApprovalTeams struct{ members map[string]bool }

func (f *fakeApprovalTeams) IsTeamOwner(context.Context, string, string) (bool, error) {
	return false, nil
}
func (f *fakeApprovalTeams) TeamOwnerID(context.Context, string) (string, error) { return "owner", nil }
func (f *fakeApprovalTeams) IsTeamMember(_ context.Context, _ string, id string) (bool, error) {
	return f.members[id], nil
}

type fakeGrantReplacer struct {
	GrantWriter
	old     []grant.Grant
	ensured []grant.GrantInput
	revoked []string
	changes []grant.Change
}

func (f *fakeGrantReplacer) List(context.Context, grant.Filter) (commontypes.Page[grant.Grant], error) {
	return commontypes.Page[grant.Grant]{Data: f.old}, nil
}
func (f *fakeGrantReplacer) Revoke(_ context.Context, id, _, _ string) (*grant.Grant, error) {
	f.revoked = append(f.revoked, id)
	return &grant.Grant{ID: id}, nil
}
func (f *fakeGrantReplacer) EnsureActive(_ context.Context, input grant.GrantInput) (grant.Change, error) {
	f.ensured = append(f.ensured, input)
	return grant.Change{}, nil
}
func (f *fakeGrantReplacer) Rollback(context.Context, grant.Change) error { return nil }

func TestWorkspaceTargetPayloadAndRoles(t *testing.T) {
	item := &wstypes.Workspace{ID: "ws_1", Name: "Workspace", TeamID: "team_1", UserID: "owner"}
	reader := &fakeWorkspaceReader{item: item, canManage: true}
	adapter := NewWorkspaceTargetAdapter(reader, &fakeApprovalTeams{members: map[string]bool{"editor": true}}, &fakeGrantReplacer{})
	target, err := adapter.Get(context.Background(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.AuthorizeCreate(context.Background(), Actor{UserID: "admin"}, target); err != nil {
		t.Fatal(err)
	}
	payload, err := adapter.ValidateSharePayload(context.Background(), Actor{UserID: "admin"}, target, map[string]any{
		"visibility": "members",
		"members":    []map[string]any{{"subject_type": "user", "subject_id": "editor", "role": "editor"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	members, ok := payload["members"].([]map[string]any)
	if !ok || len(members) != 1 || members[0]["role"] != "editor" {
		t.Fatalf("payload=%+v", payload)
	}
	if _, err := adapter.ValidateSharePayload(context.Background(), Actor{UserID: "admin"}, target, map[string]any{
		"visibility": "members", "members": []map[string]any{{"subject_type": "user", "subject_id": "editor", "role": "bad"}},
	}); err == nil {
		t.Fatal("invalid role should fail")
	}
}

func TestWorkspaceTargetFinalizeReplacesGrants(t *testing.T) {
	item := &wstypes.Workspace{ID: "ws_1", Name: "Workspace", TeamID: "team_1", UserID: "owner"}
	reader := &fakeWorkspaceReader{item: item, canManage: true}
	grants := &fakeGrantReplacer{old: []grant.Grant{
		{ID: "old-owner", SubjectType: grant.SubjectUser, SubjectID: "owner"},
		{ID: "old-viewer", SubjectType: grant.SubjectUser, SubjectID: "old"},
	}}
	adapter := NewWorkspaceTargetAdapter(reader, &fakeApprovalTeams{members: map[string]bool{"editor": true}}, grants)
	target, err := adapter.Get(context.Background(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	task := &ApprovalRequest{ID: "apr_1", RequestedBy: "admin", TargetType: TargetTypeWorkspace,
		Payload: map[string]any{"visibility": "members", "members": []any{map[string]any{"subject_type": "user", "subject_id": "editor", "role": "viewer"}}}}
	result, err := adapter.FinalizeShare(context.Background(), task, target, grants)
	if err != nil {
		t.Fatal(err)
	}
	if len(grants.revoked) != 1 || grants.revoked[0] != "old-viewer" {
		t.Fatalf("revoked=%v", grants.revoked)
	}
	if len(grants.ensured) != 1 || len(grants.ensured[0].Permissions) != 2 {
		t.Fatalf("ensured=%+v", grants.ensured)
	}
	if !reader.updated || item.Visibility != wstypes.VisibilityShared || result == nil {
		t.Fatalf("updated=%v item=%+v", reader.updated, item)
	}
}

func TestWorkspaceTargetAutoApprove(t *testing.T) {
	ctx := context.Background()
	item := &wstypes.Workspace{ID: "ws_auto", TeamID: "team_1", UserID: "owner"}
	reader := &fakeWorkspaceReader{item: item, canManage: true}
	adapter := NewWorkspaceTargetAdapter(reader, &fakeApprovalTeams{}, &fakeGrantReplacer{})
	target, _ := adapter.Get(ctx, item.ID)
	if auto, err := adapter.AutoApprove(ctx, Actor{UserID: "owner"}, target); err != nil || auto {
		t.Fatalf("owner auto=%v err=%v", auto, err)
	}
	if auto, err := adapter.AutoApprove(ctx, Actor{UserID: "admin"}, target); err != nil || !auto {
		t.Fatalf("admin auto=%v err=%v", auto, err)
	}
	reader.admin = true
	reader.canManage = false
	if auto, err := adapter.AutoApprove(ctx, Actor{UserID: "platform"}, target); err != nil || !auto {
		t.Fatalf("platform auto=%v err=%v", auto, err)
	}
}

func TestWorkspacePayloadBranches(t *testing.T) {
	ctx := context.Background()
	item := &wstypes.Workspace{ID: "ws", TeamID: "team_1", UserID: "owner"}
	adapter := NewWorkspaceTargetAdapter(&fakeWorkspaceReader{item: item}, &fakeApprovalTeams{members: map[string]bool{"u": true}}, &fakeGrantReplacer{})
	target, _ := adapter.Get(ctx, item.ID)
	cases := []map[string]any{
		{"visibility": "bad"},
		{"visibility": "members"},
		{"visibility": "members", "members": []map[string]any{{"subject_type": "bad", "subject_id": "u", "role": "viewer"}}},
		{"visibility": "members", "members": []map[string]any{{"subject_type": "user", "subject_id": "u", "role": "bad"}}},
		{"visibility": "members", "members": []map[string]any{{"subject_type": "user", "subject_id": "owner", "role": "viewer"}}},
		{"visibility": "members", "members": []map[string]any{{"subject_type": "user", "subject_id": "missing", "role": "viewer"}}},
	}
	for _, payload := range cases {
		if _, err := adapter.ValidateSharePayload(ctx, Actor{UserID: "owner"}, target, payload); err == nil {
			t.Fatalf("expected error for %+v", payload)
		}
	}
	payload, err := adapter.ValidateSharePayload(ctx, Actor{UserID: "owner"}, target, map[string]any{
		"visibility": "members",
		"members": []map[string]any{
			{"subject_type": "user", "subject_id": "u", "role": "viewer"},
			{"subject_type": "user", "subject_id": "u", "role": "editor"},
		},
	})
	if err != nil || len(payload["members"].([]map[string]any)) != 1 {
		t.Fatalf("dedupe payload=%+v err=%v", payload, err)
	}
	noTeam := &wstypes.Workspace{ID: "ws2", UserID: "owner"}
	if _, err := NewWorkspaceTargetAdapter(&fakeWorkspaceReader{item: noTeam}, &fakeApprovalTeams{}, &fakeGrantReplacer{}).ValidateSharePayload(ctx, Actor{UserID: "owner"}, &workspaceTarget{workspace: noTeam}, map[string]any{"visibility": "team"}); err == nil {
		t.Fatal("team without team should fail")
	}
}

func TestWorkspaceDesiredGrantsBranches(t *testing.T) {
	item := &wstypes.Workspace{ID: "ws", TeamID: "team", UserID: "owner"}
	if got := workspaceDesiredGrants(map[string]any{"visibility": "team"}, item); len(got) != 1 || got[0].SubjectType != grant.SubjectTeam {
		t.Fatalf("team grants=%+v", got)
	}
	if got := workspaceDesiredGrants(map[string]any{"visibility": "team"}, &wstypes.Workspace{ID: "x"}); len(got) != 0 {
		t.Fatalf("no team grants=%+v", got)
	}
	got := workspaceDesiredGrants(map[string]any{"visibility": "members", "members": []any{
		map[string]any{"subject_id": "u", "role": "bad"},
		map[string]any{"subject_id": "v", "role": "admin"},
	}}, item)
	if len(got) != 1 || len(got[0].Permissions) != 4 {
		t.Fatalf("member grants=%+v", got)
	}
}
