//go:build e2e

package approval_test

import (
	"context"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/yao/modules/approval"
	"github.com/yaoapp/yao/modules/computer"
	"github.com/yaoapp/yao/modules/grant"
	"github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
	"github.com/yaoapp/yao/openapi/oauth"
	oauthtypes "github.com/yaoapp/yao/openapi/oauth/types"
	openapiworkspaces "github.com/yaoapp/yao/openapi/workspaces"
)

func createWorkspaceMetadata(t *testing.T, computerID, ownerID, teamID, name string) *wstypes.Workspace {
	t.Helper()
	item := &wstypes.Workspace{
		ID: "ws_r43_" + uniqueSuffix(), Name: name, Scope: wstypes.ScopeTeam,
		Visibility: wstypes.VisibilityPrivate, ComputerID: computerID, Status: wstypes.StatusActive,
		Listed: true, UserID: ownerID, TeamID: teamID,
	}
	mod := model.Select("__yao.workspaces")
	if mod == nil {
		t.Fatal("workspaces model unavailable")
	}
	if err := mod.Insert(
		[]string{"id", "name", "description", "scope", "visibility", "computer_id", "remote_id", "status", "position", "pinned", "listed", "metadata", "__yao_created_by", "__yao_team_id"},
		[][]interface{}{{item.ID, item.Name, item.Description, item.Scope, item.Visibility, item.ComputerID, item.RemoteID, item.Status, item.Position, item.Pinned, item.Listed, map[string]any{}, item.UserID, item.TeamID}},
	); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	t.Cleanup(func() {
		_ = model.Select("__yao.workspaces").Delete(item.ID)
	})
	return item
}

func newWorkspaceApprovalService(t *testing.T, provider oauthtypes.UserProvider, computerService *computer.Service, grants *grant.Service) (*approval.Service, *workspace.Service, *testTeamDirectory) {
	t.Helper()
	directory := &testTeamDirectory{provider: provider}
	workspaceService := workspace.New().
		WithAccess(openapiworkspaces.NewAccess(grants, computerService)).
		WithComputers(computerService)
	service := approval.NewService(approval.Options{
		Teams:  directory,
		Grants: grants,
		Targets: []approval.TargetAdapter{
			approval.NewWorkspaceTargetAdapter(workspaceService, directory, grants),
		},
	})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap approval service: %v", err)
	}
	return service, workspaceService, directory
}

func TestE2EWorkspaceShareApproval(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)   // workspace owner
	teamOwner := createUser(t, provider) // approval approver
	editorID := createUser(t, provider)
	teamID := createTeam(t, provider, teamOwner)
	addMember(t, provider, teamID, ownerID)
	addMember(t, provider, teamID, editorID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	computer := createComputer(t, computerService, ownerID, teamID, "workspace-approval")
	item := createWorkspaceMetadata(t, computer.ID, ownerID, teamID, "R43 Workspace")
	service, workspaceService, _ := newWorkspaceApprovalService(t, provider, computerService, grants)

	dto, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "workspace", TargetID: item.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{
			"visibility": "members",
			"members":    []map[string]any{{"subject_type": "user", "subject_id": editorID, "role": "editor"}},
			"reason":     "workspace collaboration",
		},
	})
	if err != nil {
		t.Fatalf("create workspace approval: %v", err)
	}
	if dto.Status != approval.StatusPending || dto.FlowSlug != "workspace.share" || dto.TargetName != item.Name {
		t.Fatalf("created=%+v", dto)
	}
	if len(dto.CurrentApprovers) != 1 || dto.CurrentApprovers[0] != teamOwner {
		t.Fatalf("approvers=%v", dto.CurrentApprovers)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: teamOwner, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); err != nil {
		t.Fatalf("approve workspace: %v", err)
	}
	current, err := workspaceService.Get(context.Background(), workspace.Principal{System: true}, item.ID)
	if err != nil || current.Visibility != wstypes.VisibilityShared {
		t.Fatalf("visibility=%v err=%v", current, err)
	}
	decision, err := grants.Authorize(context.Background(), grant.AccessRequest{
		Subject: grant.Subject{UserID: editorID, TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceWorkspace, ID: item.ID},
		Permissions: []string{"read", "use", "write"},
	})
	if err != nil || !decision.Allowed {
		t.Fatalf("editor grant=%+v err=%v", decision, err)
	}
	if _, getErr := workspaceService.Get(context.Background(), workspace.Principal{System: true}, item.ID); getErr != nil {
		t.Fatalf("system workspace get after approval: %v", getErr)
	}
	page, err := service.List(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.RequestFilter{})
	if err != nil || page.Total != 1 || page.Data[0].TargetName != item.Name {
		t.Fatalf("list=%+v err=%v", page, err)
	}
}

func TestE2EWorkspaceShareApprovalTeamAndReject(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	teamOwner := createUser(t, provider)
	teamID := createTeam(t, provider, teamOwner)
	addMember(t, provider, teamID, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	computer := createComputer(t, computerService, ownerID, teamID, "workspace-team")
	item := createWorkspaceMetadata(t, computer.ID, ownerID, teamID, "R43 Team Workspace")
	service, workspaceService, _ := newWorkspaceApprovalService(t, provider, computerService, grants)

	dto, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "workspace", TargetID: item.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "team"},
	})
	if err != nil {
		t.Fatalf("create team approval: %v", err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: teamOwner, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); err != nil {
		t.Fatalf("approve team: %v", err)
	}
	current, err := workspaceService.Get(context.Background(), workspace.Principal{System: true}, item.ID)
	if err != nil || current.Visibility != wstypes.VisibilityShared {
		t.Fatalf("visibility=%v err=%v", current, err)
	}
	decision, err := grants.Authorize(context.Background(), grant.AccessRequest{
		Subject: grant.Subject{UserID: ownerID, TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceWorkspace, ID: item.ID},
		Permissions: []string{"read"},
	})
	if err != nil || !decision.Allowed {
		t.Fatalf("team grant=%+v err=%v", decision, err)
	}

	// Rejection must not change visibility or write grants.
	second := createWorkspaceMetadata(t, computer.ID, ownerID, teamID, "R43 Reject Workspace")
	rejected, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "workspace", TargetID: second.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "team"},
	})
	if err != nil {
		t.Fatalf("create rejected approval: %v", err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: teamOwner, TeamID: teamID}, rejected.ID, approval.DecisionRequest{Decision: "reject", Reason: "no"}); err != nil {
		t.Fatalf("reject: %v", err)
	}
	unchanged, err := workspaceService.Get(context.Background(), workspace.Principal{System: true}, second.ID)
	if err != nil || unchanged.Visibility != wstypes.VisibilityPrivate {
		t.Fatalf("rejected visibility=%v err=%v", unchanged, err)
	}

	// Cancellation must also leave the target untouched.
	third := createWorkspaceMetadata(t, computer.ID, ownerID, teamID, "R43 Cancel Workspace")
	cancelled, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "workspace", TargetID: third.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "team"},
	})
	if err != nil {
		t.Fatalf("create cancelled approval: %v", err)
	}
	if _, err := service.Cancel(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, cancelled.ID, "cancel"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	stillPrivate, err := workspaceService.Get(context.Background(), workspace.Principal{System: true}, third.ID)
	if err != nil || stillPrivate.Visibility != wstypes.VisibilityPrivate {
		t.Fatalf("cancelled visibility=%v err=%v", stillPrivate, err)
	}
}

func TestE2EWorkspaceShareAdminAutoApprove(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	adminID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, ownerID)
	addMember(t, provider, teamID, adminID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	computer := createComputer(t, computerService, ownerID, teamID, "workspace-admin")
	item := createWorkspaceMetadata(t, computer.ID, ownerID, teamID, "R43 Admin Workspace")
	_, err := grants.EnsureActive(context.Background(), grant.GrantInput{
		ResourceType: grant.ResourceWorkspace, ResourceID: item.ID,
		SubjectType: grant.SubjectUser, SubjectID: adminID, Permissions: []string{"read", "use", "write", "manage"},
		GrantedBy: ownerID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := grants.EnsureActive(context.Background(), grant.GrantInput{
		ResourceType: grant.ResourceComputer, ResourceID: computer.ID,
		SubjectType: grant.SubjectUser, SubjectID: adminID, Permissions: []string{grant.PermissionUse},
		GrantedBy: ownerID,
	}); err != nil {
		t.Fatal(err)
	}
	service, workspaceService, _ := newWorkspaceApprovalService(t, provider, computerService, grants)
	dto, err := service.Create(context.Background(), approval.Actor{UserID: adminID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "workspace", TargetID: item.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "team"},
	})
	if err != nil {
		t.Fatalf("admin auto approval: %v", err)
	}
	if dto.Status != approval.StatusApproved {
		t.Fatalf("admin status=%s", dto.Status)
	}
	current, err := workspaceService.Get(context.Background(), workspace.Principal{System: true}, item.ID)
	if err != nil || current.Visibility != wstypes.VisibilityShared {
		t.Fatalf("admin visibility=%v err=%v", current, err)
	}
}

func TestE2EWorkspaceApprovalExpire(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	teamOwner := createUser(t, provider)
	teamID := createTeam(t, provider, teamOwner)
	addMember(t, provider, teamID, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	computer := createComputer(t, computerService, ownerID, teamID, "workspace-expire")
	item := createWorkspaceMetadata(t, computer.ID, ownerID, teamID, "R43 Expire Workspace")
	service, workspaceService, _ := newWorkspaceApprovalService(t, provider, computerService, grants)
	dto, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "workspace", TargetID: item.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "team"},
	})
	if err != nil {
		t.Fatal(err)
	}
	requestModel := model.Select("__yao.approval_requests")
	if requestModel == nil {
		t.Fatal("approval_requests model unavailable")
	}
	past := time.Now().Add(-time.Hour)
	if err := requestModel.Update(dto.ID, map[string]any{"expires_at": past}); err != nil {
		t.Fatal(err)
	}
	count, err := service.ExpireDue(context.Background(), time.Now(), 10)
	if err != nil || count != 1 {
		t.Fatalf("expire count=%d err=%v", count, err)
	}
	current, err := service.Get(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID)
	if err != nil || current.Status != approval.StatusExpired {
		t.Fatalf("expired=%+v err=%v", current, err)
	}
	workspaceItem, err := workspaceService.Get(context.Background(), workspace.Principal{System: true}, item.ID)
	if err != nil || workspaceItem.Visibility != wstypes.VisibilityPrivate {
		t.Fatalf("expired workspace=%v err=%v", workspaceItem, err)
	}
	sweepCtx, cancel := context.WithCancel(context.Background())
	go service.RunSweeper(sweepCtx, time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	cancel()
}

func TestE2EWorkspaceTargetGetters(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	computer := createComputer(t, computerService, ownerID, teamID, "workspace-get")
	item := createWorkspaceMetadata(t, computer.ID, ownerID, teamID, "R43 Getter Workspace")
	_, workspaceService, directory := newWorkspaceApprovalService(t, provider, computerService, grants)
	adapter := approval.NewWorkspaceTargetAdapter(workspaceService, directory, grants)
	target, err := adapter.Get(context.Background(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if target.Type() != "workspace" || target.ID() != item.ID || target.Name() != item.Name || target.TeamID() != teamID || target.OwnerID() != ownerID {
		t.Fatalf("target getters: %+v", target)
	}
}
