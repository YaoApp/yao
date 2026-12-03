package approval

import (
	"context"
	"errors"
	"strings"
	"testing"

	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
)

func TestComputerTargetContract(t *testing.T) {
	computer := &computertypes.Computer{ID: "cmp_1", Name: "Computer", TeamID: "team_1", UserID: "owner", Visibility: computertypes.VisibilityPrivate}
	target := &computerTarget{computer: computer}
	if target.Type() != TargetTypeComputer || target.ID() != "cmp_1" || target.Name() != "Computer" || target.TeamID() != "team_1" || target.OwnerID() != "owner" {
		t.Fatalf("target=%+v", target)
	}
	reader := &stubComputerReader{items: map[string]*computertypes.Computer{"cmp_1": computer}}
	adapter := NewComputerTargetAdapter(reader, &fakeApprovalTeams{}, &fakeGrantReplacer{})
	if adapter.Type() != TargetTypeComputer {
		t.Fatalf("adapter type=%s", adapter.Type())
	}
	got, err := adapter.Get(context.Background(), "cmp_1")
	if err != nil || got.ID() != "cmp_1" {
		t.Fatalf("get=%v err=%v", got, err)
	}
	if name, err := adapter.Name(context.Background(), got); err != nil || name != "Computer" {
		t.Fatalf("name=%s err=%v", name, err)
	}
	if err := adapter.AuthorizeCreate(context.Background(), Actor{UserID: "owner"}, got); err != nil {
		t.Fatal(err)
	}
	if auto, err := adapter.AutoApprove(context.Background(), Actor{UserID: "owner"}, got); err != nil || auto {
		t.Fatalf("auto=%v err=%v", auto, err)
	}
	if _, err := adapter.ValidateSharePayload(context.Background(), Actor{UserID: "owner"}, got, map[string]any{"visibility": "team"}); err != nil {
		t.Fatalf("validate=%v", err)
	}
}

func TestTargetPayloadHelpers(t *testing.T) {
	computer := &computertypes.Computer{ID: "cmp_1", TeamID: "team_1", UserID: "owner"}
	targets, err := computerGrantTargets(map[string]any{"visibility": "members", "member_ids": []string{"u1", "u1"}}, computer)
	if err != nil || len(targets) != 1 {
		t.Fatalf("targets=%+v err=%v", targets, err)
	}
	if _, err := computerGrantTargets(map[string]any{"visibility": "bad"}, computer); err == nil {
		t.Fatal("expected invalid visibility")
	}
	visibility, err := computerShareVisibility(map[string]any{"visibility": "team"})
	if err != nil || visibility != "team" {
		t.Fatalf("visibility=%s err=%v", visibility, err)
	}
	if _, err := computerShareVisibility(map[string]any{"visibility": "bad"}); err == nil {
		t.Fatal("expected invalid visibility")
	}
	if _, err := validateComputerSharePayload(context.Background(), nil, "team_1", "owner", map[string]any{"visibility": "team", "reason": strings.Repeat("x", 501)}); err == nil {
		t.Fatal("long reason should fail")
	}
	if _, err := validateComputerSharePayload(context.Background(), &fakeApprovalTeams{members: map[string]bool{"u": true}}, "team_1", "owner", map[string]any{"visibility": "members", "member_ids": []string{"u", "u"}}); err != nil {
		t.Fatalf("dedupe member: %v", err)
	}
	workspace := &computerTarget{computer: computer}
	if _, err := validateComputerSharePayload(context.Background(), &fakeApprovalTeams{}, "team_1", "owner", map[string]any{"visibility": "members", "member_ids": []string{}}); err == nil {
		t.Fatal("expected empty members")
	}
	if _, err := validateComputerSharePayload(context.Background(), nil, "team_1", "owner", map[string]any{"visibility": "team"}); err != nil {
		t.Fatalf("team payload: %v", err)
	}
	if _, err := validateComputerSharePayload(context.Background(), &fakeApprovalTeams{}, "team_1", "owner", map[string]any{"visibility": "members", "member_ids": []string{"owner"}}); err == nil {
		t.Fatal("requester member should fail")
	}
	if _, err := validateComputerSharePayload(context.Background(), &fakeApprovalTeams{members: map[string]bool{"u": true}}, "team_1", "owner", map[string]any{"visibility": "members", "member_ids": []string{"u"}}); err != nil {
		t.Fatalf("valid member: %v", err)
	}
	if _, err := validateComputerSharePayload(context.Background(), nil, "team_1", "owner", map[string]any{"visibility": "bad"}); err == nil {
		t.Fatal("expected invalid payload")
	}
	_ = workspace
	if len(workspaceRolePermissions("viewer")) != 2 || len(workspaceRolePermissions("editor")) != 3 || len(workspaceRolePermissions("admin")) != 4 || len(workspaceRolePermissions("bad")) != 0 {
		t.Fatal("workspace role permissions")
	}
}

func TestRollbackHelpers(t *testing.T) {
	grants := &fakeGrantReplacer{}
	_ = rollbackGrants(context.Background(), grants, []grant.Change{{Grant: &grant.Grant{}}})
	item := &workspaceTarget{workspace: &wstypes.Workspace{ID: "ws_1", UserID: "owner", TeamID: "team_1", Visibility: wstypes.VisibilityPrivate}}
	fake := &fakeWorkspaceReader{item: item.workspace, canManage: true}
	adapter := NewWorkspaceTargetAdapter(fake, &fakeApprovalTeams{members: map[string]bool{"u": true}}, &fakeGrantReplacer{})
	result := &FinalizeResult{State: map[string]any{"previous_visibility": "private", "visibility_changed": true, "revoked": []grant.Grant{{ID: "old", SubjectType: "user", SubjectID: "u"}}}, Changes: []grant.Change{{}}}
	if err := adapter.RollbackShare(context.Background(), &ApprovalRequest{ID: "apr"}, item, result); err != nil {
		t.Fatal(err)
	}
	rollbackWorkspaceFinalize(context.Background(), &fakeGrantReplacer{}, []grant.Change{{}}, &fakeGrantReplacer{}, []grant.Grant{{ID: "old", SubjectID: "u"}}, item, true)
}

func TestEventPayloadAndHandler(t *testing.T) {
	payload := eventPayload(&ApprovalRequest{ID: "apr", TargetType: "workspace", TargetID: "ws", Status: StatusPending, TeamID: "team", DecidedBy: "u"}, "reason")
	if payload["approval_id"] != "apr" || payload["team_id"] != "team" || payload["reason"] != "reason" {
		t.Fatalf("payload=%+v", payload)
	}
	if len(eventPayload(nil, "")) != 0 {
		t.Fatal("nil payload should be empty")
	}
	h := &approvalEventHandler{}
	h.Handle(context.Background(), nil, nil)
	if err := h.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyValidateSharePayload(t *testing.T) {
	if _, err := validateSharePayload(context.Background(), nil, "t", "u", map[string]any{"visibility": "bad"}); err == nil {
		t.Fatal("expected invalid visibility")
	}
	if _, err := validateSharePayload(context.Background(), nil, "t", "u", map[string]any{"visibility": "team"}); err != nil {
		t.Fatalf("team: %v", err)
	}
	if _, err := validateSharePayload(context.Background(), nil, "t", "u", map[string]any{"visibility": "members"}); err == nil {
		t.Fatal("expected member_ids required")
	}
	if _, err := validateSharePayload(context.Background(), nil, "t", "u", map[string]any{"visibility": "members", "member_ids": []string{"u"}}); err == nil {
		t.Fatal("requester should fail")
	}
	if _, err := validateSharePayload(context.Background(), &fakeApprovalTeams{members: map[string]bool{"m": true}}, "t", "u", map[string]any{"visibility": "members", "member_ids": []string{"m"}}); err != nil {
		t.Fatalf("valid: %v", err)
	}
}

func TestComputerRollbackVisibilityAndWorkspaceRollback(t *testing.T) {
	ctx := context.Background()
	computer := &computertypes.Computer{ID: "cmp_1", Name: "c", TeamID: "team_1", UserID: "owner", Visibility: computertypes.VisibilityTeam}
	reader := &stubComputerReader{items: map[string]*computertypes.Computer{"cmp_1": computer}}
	adapter := NewComputerTargetAdapter(reader, &fakeApprovalTeams{}, &fakeGrantReplacer{})
	target, _ := adapter.Get(ctx, "cmp_1")
	if err := adapter.RollbackShare(ctx, &ApprovalRequest{ID: "apr"}, target, &FinalizeResult{
		Changes: []grant.Change{{}},
		State:   map[string]any{"previous_visibility": computertypes.VisibilityPrivate, "visibility_changed": true},
	}); err != nil {
		t.Fatal(err)
	}
	item := &workspaceTarget{workspace: &wstypes.Workspace{ID: "ws", UserID: "owner", TeamID: "team", Visibility: wstypes.VisibilityPrivate}}
	ws := &fakeWorkspaceReader{item: item.workspace, canManage: true}
	wsAdapter := NewWorkspaceTargetAdapter(ws, &fakeApprovalTeams{members: map[string]bool{"u": true}}, &fakeGrantReplacer{})
	if err := wsAdapter.RollbackShare(ctx, &ApprovalRequest{ID: "apr"}, item, &FinalizeResult{
		Changes: []grant.Change{{}},
		State:   map[string]any{"previous_visibility": wstypes.VisibilityPrivate, "visibility_changed": true, "revoked": []grant.Grant{{ID: "old", SubjectType: grant.SubjectUser, SubjectID: "u"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if item.workspace.Visibility != wstypes.VisibilityPrivate {
		t.Fatalf("workspace visibility=%s", item.workspace.Visibility)
	}
}

type errorGrantWriter struct{ fakeGrantReplacer }

func (e *errorGrantWriter) Rollback(context.Context, grant.Change) error {
	return errors.New("rollback")
}
func (e *errorGrantWriter) EnsureActive(context.Context, grant.GrantInput) (grant.Change, error) {
	return grant.Change{}, errors.New("ensure")
}

func TestTargetRollbackFailures(t *testing.T) {
	ctx := context.Background()
	computer := &computertypes.Computer{ID: "cmp", Name: "c", TeamID: "team", UserID: "owner"}
	reader := &stubComputerReader{items: map[string]*computertypes.Computer{"cmp": computer}}
	adapter := NewComputerTargetAdapter(reader, &fakeApprovalTeams{}, &errorGrantWriter{})
	target, _ := adapter.Get(ctx, "cmp")
	if err := adapter.RollbackShare(ctx, &ApprovalRequest{}, target, &FinalizeResult{Changes: []grant.Change{{}}}); err == nil {
		t.Fatal("computer rollback failure expected")
	}
	ws := &workspaceTarget{workspace: &wstypes.Workspace{ID: "ws", TeamID: "team", UserID: "owner"}}
	wsReader := &fakeWorkspaceReader{item: ws.workspace}
	wsAdapter := NewWorkspaceTargetAdapter(wsReader, &fakeApprovalTeams{}, &errorGrantWriter{})
	if err := wsAdapter.RollbackShare(ctx, &ApprovalRequest{}, ws, &FinalizeResult{Changes: []grant.Change{{}}}); err == nil {
		t.Fatal("workspace rollback failure expected")
	}
	if err := validateCreateShape(CreateRequest{TargetType: "workspace", TargetID: "x", RequestType: RequestTypeShare, Action: ActionGrant}); err != nil {
		t.Fatal(err)
	}
	if err := validateCreateShape(CreateRequest{TargetType: "", RequestType: RequestTypeShare, Action: ActionGrant}); !errors.Is(err, ErrInvalid) {
		t.Fatal("empty target should fail")
	}
	if err := validateCreateShape(CreateRequest{TargetType: "workspace", RequestType: "bad", Action: ActionGrant}); !errors.Is(err, ErrInvalid) {
		t.Fatal("bad request should fail")
	}
}

func TestMoreTargetBranches(t *testing.T) {
	ctx := context.Background()
	computer := &computertypes.Computer{ID: "cmp", TeamID: "team"}
	if _, err := computerGrantTargets(map[string]any{"visibility": "members"}, computer); err == nil {
		t.Fatal("empty members expected")
	}
	if _, err := computerGrantTargets(map[string]any{"visibility": "bad"}, computer); err == nil {
		t.Fatal("bad visibility expected")
	}
	if _, err := validateComputerSharePayload(ctx, nil, "team", "u", map[string]any{"visibility": "members", "member_ids": []string{"x"}}); err == nil {
		t.Fatal("nil team expected")
	}
	if _, err := validateComputerSharePayload(ctx, &fakeApprovalTeams{}, "team", "u", map[string]any{"visibility": "team", "reason": strings.Repeat("x", 501)}); err == nil {
		t.Fatal("long reason expected")
	}
	if _, err := validateSharePayload(ctx, nil, "team", "u", map[string]any{"visibility": "team", "reason": strings.Repeat("x", 501)}); err == nil {
		t.Fatal("legacy long reason expected")
	}
	if _, err := validateSharePayload(ctx, nil, "team", "u", map[string]any{"visibility": "members", "member_ids": make([]string, 101)}); err == nil {
		t.Fatal("legacy too many expected")
	}
	item := &wstypes.Workspace{ID: "ws", TeamID: "team", UserID: "owner"}
	if got := workspaceDesiredGrants(map[string]any{"visibility": "members", "members": []any{map[string]any{"subject_id": "u", "role": "bad"}}}, item); len(got) != 0 {
		t.Fatalf("bad role grants=%+v", got)
	}
	if err := validateCreateShape(CreateRequest{TargetType: "workspace", TargetID: "x", RequestType: RequestTypeShare, Action: "bad"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("bad action expected")
	}
}
