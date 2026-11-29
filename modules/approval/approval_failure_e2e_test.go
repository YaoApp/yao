//go:build e2e

package approval_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/modules/approval"
	"github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	"github.com/yaoapp/yao/openapi/oauth"
)

type failingGrantWriter struct {
	inner       approval.GrantWriter
	failAt      int
	rollbackErr bool
	calls       int
}

func (w *failingGrantWriter) EnsureActive(ctx context.Context, input grant.GrantInput) (grant.Change, error) {
	w.calls++
	if w.failAt > 0 && w.calls >= w.failAt {
		return grant.Change{}, errors.New("grant write failed")
	}
	return w.inner.EnsureActive(ctx, input)
}

func (w *failingGrantWriter) Rollback(ctx context.Context, change grant.Change) error {
	if w.rollbackErr {
		return errors.New("grant rollback failed")
	}
	return w.inner.Rollback(ctx, change)
}

type failingComputerReader struct {
	inner          approval.ComputerReader
	failVisibility bool
}

func (r *failingComputerReader) Get(ctx context.Context, id string) (*computertypes.Computer, error) {
	return r.inner.Get(ctx, id)
}
func (r *failingComputerReader) SetVisibility(ctx context.Context, id, visibility string) (*computertypes.Computer, error) {
	if r.failVisibility {
		return nil, errors.New("visibility failed")
	}
	return r.inner.SetVisibility(ctx, id, visibility)
}

type emptyTeamDirectory struct{ *testTeamDirectory }

func (d *emptyTeamDirectory) TeamOwnerID(ctx context.Context, teamID string) (string, error) {
	return "", nil
}

type notFoundFlowStore struct{}

func (notFoundFlowStore) ResolveActive(context.Context, approval.FlowKey, string) (*approval.Flow, error) {
	return nil, approval.ErrFlowNotFound
}
func (notFoundFlowStore) Activate(context.Context, *approval.Flow) error { return nil }

func setupWithService(t *testing.T, grants approval.GrantWriter, computers approval.ComputerReader, teams approval.TeamDirectory) (*approval.Service, *approval.Service, *computer.Service, string, string, string, string) {
	t.Helper()
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	otherID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	addMember(t, provider, teamID, otherID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	base := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := base.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap base: %v", err)
	}
	service := approval.NewService(approval.Options{Computers: computers, Teams: teams, Grants: grants})
	return base, service, computerService, ownerID, memberID, teamID, otherID
}

func failingService(t *testing.T, grantWriter approval.GrantWriter, reader approval.ComputerReader, directory approval.TeamDirectory) (*approval.Service, *computer.Service, string, string, string, string) {
	t.Helper()
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	if directory == nil {
		directory = &testTeamDirectory{provider: provider}
	}
	service := approval.NewService(approval.Options{Computers: reader, Teams: directory, Grants: grantWriter})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	return service, computerService, ownerID, memberID, teamID, ""
}

func TestE2EFinalizeVisibilityRollback(t *testing.T) {
	realComputer := computer.New().WithTokens(oauth.OAuth)
	service, computerService, ownerID, memberID, teamID, _ := failingService(t, grant.New(), &failingComputerReader{inner: realComputer, failVisibility: true}, nil)
	computer := createComputer(t, computerService, memberID, teamID, "vis-fail")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); err == nil {
		t.Fatal("visibility failure must fail finalize")
	}
	pending, err := service.Get(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, dto.ID)
	if err != nil || pending.Status != approval.StatusPending {
		t.Fatalf("request should remain pending: %+v err=%v", pending, err)
	}
	updated, _ := computerService.Get(context.Background(), computer.ID)
	if updated.Visibility != computertypes.VisibilityPrivate {
		t.Fatalf("visibility must rollback: %s", updated.Visibility)
	}
	if decision, _ := grant.New().Authorize(context.Background(), grant.AccessRequest{Subject: grant.Subject{TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: computer.ID}, Permissions: []string{grant.PermissionUse}}); decision.Allowed {
		t.Fatal("grant must rollback")
	}
}

func TestE2EFinalizePartialGrantRollback(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	otherID := createUser(t, provider)
	secondID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	addMember(t, provider, teamID, otherID)
	addMember(t, provider, teamID, secondID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	writer := &failingGrantWriter{inner: grant.New(), failAt: 2}
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: writer})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "grant-fail")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "members", "member_ids": []string{otherID, secondID}}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); err == nil {
		t.Fatal("grant failure must fail finalize")
	}
	pending, err := service.Get(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, dto.ID)
	if err != nil || pending.Status != approval.StatusPending {
		t.Fatalf("request should remain pending: %+v err=%v", pending, err)
	}
	if decision, _ := grant.New().Authorize(context.Background(), grant.AccessRequest{Subject: grant.Subject{UserID: otherID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: computer.ID}, Permissions: []string{grant.PermissionUse}}); decision.Allowed {
		t.Fatal("partial grant must rollback")
	}
}

func TestE2EFinalizeRollbackFailure(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	writer := &failingGrantWriter{inner: grant.New(), rollbackErr: true}
	reader := &failingComputerReader{inner: computerService, failVisibility: true}
	service := approval.NewService(approval.Options{Computers: reader, Teams: &testTeamDirectory{provider: provider}, Grants: writer})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "rollback-fail")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, err = service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"})
	if !errors.Is(err, approval.ErrRollbackFailed) {
		t.Fatalf("err=%v want ErrRollbackFailed", err)
	}
}

func TestE2EAutoCreateRollbackAndDelete(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	writer := &failingGrantWriter{inner: grant.New(), failAt: 1}
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: writer})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, ownerID, teamID, "auto-fail")
	if _, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); err == nil {
		t.Fatal("auto finalize failure must fail create")
	}
	page, err := service.List(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.RequestFilter{})
	if err != nil || page.Total != 0 {
		t.Fatalf("auto failure must delete request: %+v err=%v", page, err)
	}
}

func TestE2EDecideCancelErrorsAndRepair(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	outsiderID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	newPending := func() *approval.ApprovalDTO {
		computer := createComputer(t, computerService, memberID, teamID, "errors")
		dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
		if err != nil {
			t.Fatalf("create pending: %v", err)
		}
		return dto
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, "missing", approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrNotFound) {
		t.Fatalf("missing decide err=%v", err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: outsiderID, TeamID: teamID}, newPending().ID, approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrForbidden) {
		t.Fatalf("outsider decide err=%v", err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, newPending().ID, approval.DecisionRequest{Decision: "bad"}); !errors.Is(err, approval.ErrInvalid) {
		t.Fatalf("bad decision err=%v", err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, newPending().ID, approval.DecisionRequest{Decision: "approve", Reason: string(make([]byte, 501))}); !errors.Is(err, approval.ErrInvalid) {
		t.Fatalf("long reason err=%v", err)
	}
	terminal := newPending()
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, terminal.ID, approval.DecisionRequest{Decision: "reject"}); err != nil {
		t.Fatalf("terminal reject: %v", err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, terminal.ID, approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrNotPending) {
		t.Fatalf("terminal decide err=%v", err)
	}
	if _, err := service.Cancel(context.Background(), approval.Actor{UserID: outsiderID, TeamID: teamID}, newPending().ID, ""); !errors.Is(err, approval.ErrForbidden) {
		t.Fatalf("cancel outsider err=%v", err)
	}
	if _, err := service.Cancel(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, "missing", ""); !errors.Is(err, approval.ErrNotFound) {
		t.Fatalf("cancel missing err=%v", err)
	}
	adminCancel := newPending()
	if _, err := service.Cancel(context.Background(), approval.Actor{UserID: outsiderID, IsAdmin: true}, adminCancel.ID, "admin"); err != nil {
		t.Fatalf("admin cancel: %v", err)
	}
	// Seed a stale finalization claim directly through the real store.
	store := approval.NewModelRequestStore()
	stale := newPending()
	affected, err := store.UpdateWhere(context.Background(), approval.RequestWhere{ID: stale.ID, Status: approval.StatusPending, Revision: intPtrTest(0)}, maps.MapStrAny{"finalizing_at": time.Now().UTC().Add(-time.Hour), "revision": 1})
	if err != nil || affected != 1 {
		t.Fatalf("stale claim affected=%d err=%v", affected, err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, stale.ID, approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrFinalizing) {
		t.Fatalf("finalizing decide err=%v", err)
	}
	if _, err := service.Cancel(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, stale.ID, ""); !errors.Is(err, approval.ErrFinalizing) {
		t.Fatalf("finalizing cancel err=%v", err)
	}
	n, err := service.RepairFinalization(context.Background(), time.Now().UTC(), 100)
	if err != nil || n < 1 {
		t.Fatalf("repair n=%d err=%v", n, err)
	}
	if err := store.Delete(context.Background(), stale.ID); err != nil {
		t.Fatalf("store delete: %v", err)
	}
}

func intPtrTest(value int) *int { return &value }

func TestE2EIntermediateAndUnsupportedFlows(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "intermediate")
	store := approval.NewModelRequestStore()
	makeTask := func(step1Mode, step2Mode, approverType string) *approval.ApprovalRequest {
		task := &approval.ApprovalRequest{
			ID: approval.NewApprovalID(), TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant",
			Status: approval.StatusPending, RequestedBy: memberID, TeamID: teamID, CurrentStep: 1,
			CurrentApprovers: []string{ownerID}, Revision: 0, PendingKey: "pending_" + approval.NewApprovalID(),
			FlowID: approval.NewFlowID(), FlowSlug: "computer.share.multi", FlowVersion: 1,
			Flow: &approval.Flow{ID: approval.NewFlowID(), Slug: "computer.share.multi", Name: "multi", Version: 1, TargetType: "computer", RequestType: "share", Action: "grant", Scope: "system", Steps: []approval.FlowStep{
				{StepNo: 1, Name: "owner1", ApproverType: approverType, Mode: step1Mode, RequiredCount: 1},
				{StepNo: 2, Name: "owner2", ApproverType: "team_owner", Mode: step2Mode, RequiredCount: 1},
			}},
			Payload: map[string]any{"visibility": "team"}, History: []approval.HistoryEntry{},
		}
		if err := store.Create(context.Background(), task); err != nil {
			t.Fatalf("insert task: %v", err)
		}
		return task
	}
	multi := makeTask("any", "any", "team_owner")
	intermediate, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, multi.ID, approval.DecisionRequest{Decision: "approve"})
	if err != nil || intermediate.CurrentStep != 2 || intermediate.Status != approval.StatusPending {
		t.Fatalf("intermediate: %+v err=%v", intermediate, err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, multi.ID, approval.DecisionRequest{Decision: "approve"}); err != nil {
		t.Fatalf("final multi: %v", err)
	}
	all := makeTask("all", "any", "team_owner")
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, all.ID, approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrApproverUnsupported) {
		t.Fatalf("all mode err=%v", err)
	}
	user := makeTask("any", "any", "user")
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, user.ID, approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrApproverUnsupported) {
		t.Fatalf("user approver err=%v", err)
	}
}

func TestE2EFlowErrorsAndDirectory(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	computer := createComputer(t, computerService, memberID, teamID, "flow-errors")
	flowStore := approval.NewModelFlowStore()
	invalid := &approval.Flow{ID: approval.NewFlowID(), Slug: "computer.share.invalid", Name: "invalid", Version: 1, TargetType: "computer", RequestType: "share", Action: "grant", Scope: "team", TeamID: teamID, Steps: nil}
	if err := flowStore.Activate(context.Background(), invalid); !errors.Is(err, approval.ErrFlowInvalid) {
		t.Fatalf("activate invalid err=%v", err)
	}
	valid := &approval.Flow{ID: approval.NewFlowID(), Slug: "computer.share.valid", Name: "valid", Version: 2, TargetType: "computer", RequestType: "share", Action: "grant", Scope: "team", TeamID: teamID, Steps: []approval.FlowStep{{StepNo: 1, Name: "owner", ApproverType: "team_owner", Mode: "any", RequiredCount: 1}}}
	if err := flowStore.Activate(context.Background(), valid); err != nil {
		t.Fatalf("activate valid: %v", err)
	}
	base := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	empty := approval.NewService(approval.Options{Computers: computerService, Teams: &emptyTeamDirectory{&testTeamDirectory{provider: provider}}, Grants: grant.New()})
	if _, err := empty.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrNoApprovers) {
		t.Fatalf("empty owner err=%v", err)
	}
	missing := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New(), Flows: notFoundFlowStore{}})
	if _, err := missing.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrFlowNotFound) {
		t.Fatalf("missing flow err=%v", err)
	}
	if _, err := flowStore.ResolveActive(context.Background(), approval.FlowKey{TargetType: "vault", RequestType: "share", Action: "grant"}, ""); !errors.Is(err, approval.ErrFlowNotFound) {
		t.Fatalf("resolve missing err=%v", err)
	}
	if err := base.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap idempotent: %v", err)
	}
}

func TestE2EListAdminAndSweeper(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "admin-list")
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); err != nil {
		t.Fatalf("create: %v", err)
	}
	page, err := service.List(context.Background(), approval.Actor{UserID: "admin", IsAdmin: true}, approval.RequestFilter{TargetType: "computer", Pagination: approval.RequestFilter{}.Pagination})
	if err != nil || page.Total < 1 {
		t.Fatalf("admin list: %+v err=%v", page, err)
	}
	if _, err := service.List(context.Background(), approval.Actor{}, approval.RequestFilter{}); !errors.Is(err, approval.ErrForbidden) {
		t.Fatalf("empty actor list err=%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service.RunSweeper(ctx, time.Millisecond)
	if n, err := service.ExpireDue(context.Background(), time.Now().Add(72*time.Hour), 100); err != nil || n < 1 {
		t.Fatalf("expire n=%d err=%v", n, err)
	}
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
}

func TestE2EFlowActivateVersion(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	flowStore := approval.NewModelFlowStore()
	steps := []approval.FlowStep{{StepNo: 1, Name: "owner", ApproverType: "team_owner", Mode: "any", RequiredCount: 1}}
	v1 := &approval.Flow{ID: approval.NewFlowID(), Slug: "computer.share.team", Name: "team flow", Version: 1, TargetType: "computer", RequestType: "share", Action: "grant", Scope: "team", TeamID: teamID, Steps: steps}
	if err := flowStore.Activate(context.Background(), v1); err != nil {
		t.Fatalf("activate v1: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "flow-v1")
	first, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil || first.FlowVersion != 1 {
		t.Fatalf("create v1: %+v err=%v", first, err)
	}
	v2 := *v1
	v2.ID = approval.NewFlowID()
	v2.Version = 2
	if err := flowStore.Activate(context.Background(), &v2); err != nil {
		t.Fatalf("activate v2: %v", err)
	}
	computer2 := createComputer(t, computerService, memberID, teamID, "flow-v2")
	second, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer2.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil || second.FlowVersion != 2 {
		t.Fatalf("create v2: %+v err=%v", second, err)
	}
	old, err := service.Get(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, first.ID)
	if err != nil || old.FlowVersion != 1 {
		t.Fatalf("old snapshot changed: %+v err=%v", old, err)
	}
}
