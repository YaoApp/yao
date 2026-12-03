//go:build e2e

package approval_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/modules/approval"
	"github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	commontypes "github.com/yaoapp/yao/modules/types"
	"github.com/yaoapp/yao/openapi/oauth"
)

type mutatingComputerReader struct {
	inner  approval.ComputerReader
	store  approval.RequestStore
	taskID string
}

func (r *mutatingComputerReader) Get(ctx context.Context, id string) (*computertypes.Computer, error) {
	return r.inner.Get(ctx, id)
}
func (r *mutatingComputerReader) SetVisibility(ctx context.Context, id, visibility string) (*computertypes.Computer, error) {
	item, err := r.inner.SetVisibility(ctx, id, visibility)
	if err == nil && r.taskID != "" {
		task, getErr := r.store.Get(ctx, r.taskID)
		if getErr != nil {
			return nil, fmt.Errorf("force finalization race: %w", getErr)
		}
		if _, updateErr := r.store.UpdateWhere(ctx, approval.RequestWhere{ID: task.ID, Status: approval.StatusPending, Revision: intPtrTest(task.Revision)}, maps.MapStrAny{"revision": task.Revision + 1}); updateErr != nil {
			return nil, fmt.Errorf("force finalization race: %w", updateErr)
		}
		r.taskID = ""
	}
	return item, err
}

type failingGetReader struct {
	inner approval.ComputerReader
}

func (r *failingGetReader) Get(ctx context.Context, id string) (*computertypes.Computer, error) {
	return nil, errors.New("computer unavailable")
}
func (r *failingGetReader) SetVisibility(ctx context.Context, id, visibility string) (*computertypes.Computer, error) {
	return r.inner.SetVisibility(ctx, id, visibility)
}

type mutatingTeamDirectory struct {
	inner  approval.TeamDirectory
	store  approval.RequestStore
	taskID string
}

func (d *mutatingTeamDirectory) IsTeamOwner(ctx context.Context, teamID, userID string) (bool, error) {
	ok, err := d.inner.IsTeamOwner(ctx, teamID, userID)
	if ok && d.taskID != "" {
		task, getErr := d.store.Get(ctx, d.taskID)
		if getErr != nil {
			return false, fmt.Errorf("force owner race: %w", getErr)
		}
		if _, updateErr := d.store.UpdateWhere(ctx, approval.RequestWhere{ID: task.ID, Status: approval.StatusPending, Revision: intPtrTest(task.Revision)}, maps.MapStrAny{"revision": task.Revision + 1}); updateErr != nil {
			return false, fmt.Errorf("force owner race: %w", updateErr)
		}
		d.taskID = ""
	}
	return ok, err
}
func (d *mutatingTeamDirectory) TeamOwnerID(ctx context.Context, teamID string) (string, error) {
	return d.inner.TeamOwnerID(ctx, teamID)
}
func (d *mutatingTeamDirectory) IsTeamMember(ctx context.Context, teamID, userID string) (bool, error) {
	return d.inner.IsTeamMember(ctx, teamID, userID)
}

func TestE2EFinalCASFailureRollback(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	store := approval.NewModelRequestStore()
	base := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := base.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "final-cas")
	dto, err := base.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	reader := &mutatingComputerReader{inner: computerService, store: store, taskID: dto.ID}
	service := approval.NewService(approval.Options{Computers: reader, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	_, err = service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"})
	if !errors.Is(err, approval.ErrConflict) {
		t.Fatalf("final CAS err=%v want conflict", err)
	}
	updated, _ := computerService.Get(context.Background(), computer.ID)
	if updated.Visibility != computertypes.VisibilityPrivate {
		t.Fatalf("visibility rollback failed: %s", updated.Visibility)
	}
	if decision, _ := grant.New().Authorize(context.Background(), grant.AccessRequest{Subject: grant.Subject{TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: computer.ID}, Permissions: []string{grant.PermissionUse}}); decision.Allowed {
		t.Fatal("grant rollback failed")
	}
	raw, err := store.Get(context.Background(), dto.ID)
	if err != nil || raw.FinalizingAt == nil {
		t.Fatalf("finalization should remain for repair: %+v err=%v", raw, err)
	}
	n, err := service.RepairFinalization(context.Background(), raw.FinalizingAt.Add(time.Second), 100)
	if err != nil || n != 1 {
		t.Fatalf("repair n=%d err=%v", n, err)
	}
}

func TestE2EFinalizeComputerMissing(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	base := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := base.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "missing-computer")
	dto, err := base.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	service := approval.NewService(approval.Options{Computers: &failingGetReader{inner: computerService}, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrComputerNotFound) {
		t.Fatalf("missing computer err=%v", err)
	}
}

func TestE2ECASConflict(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	store := approval.NewModelRequestStore()
	base := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := base.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "cas-conflict")
	dto, err := base.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	directory := &mutatingTeamDirectory{inner: &testTeamDirectory{provider: provider}, store: store, taskID: dto.ID}
	service := approval.NewService(approval.Options{Computers: computerService, Teams: directory, Grants: grant.New()})
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "reject"}); !errors.Is(err, approval.ErrConflict) {
		t.Fatalf("cas conflict err=%v", err)
	}
}

func TestE2ECreateValidationBranches(t *testing.T) {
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
	computer := createComputer(t, computerService, memberID, teamID, "create-validation")
	valid := func() approval.CreateRequest {
		return approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}
	}
	if _, err := service.Create(context.Background(), approval.Actor{}, valid()); !errors.Is(err, approval.ErrForbidden) {
		t.Fatalf("empty actor err=%v", err)
	}
	if _, err := service.Create(context.Background(), approval.Actor{UserID: outsiderID, TeamID: teamID}, valid()); !errors.Is(err, approval.ErrForbidden) {
		t.Fatalf("not owner err=%v", err)
	}
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: "missing", RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrComputerNotFound) {
		t.Fatalf("missing computer err=%v", err)
	}
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "vault", TargetID: computer.ID, RequestType: "share", Action: "grant"}); !errors.Is(err, approval.ErrUnsupportedTarget) {
		t.Fatalf("bad shape err=%v", err)
	}
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", TeamID: "other", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrInvalid) {
		t.Fatalf("team mismatch err=%v", err)
	}
	userComputer, err := computerService.Create(context.Background(), computertypes.CreateComputerRequest{NodeID: "node-user-" + uniqueSuffix(), Name: "user", ProviderType: "local", Scope: computertypes.ScopeUser, Visibility: computertypes.VisibilityPrivate, Status: computertypes.StatusOffline, UserID: memberID})
	if err != nil {
		t.Fatalf("create user computer: %v", err)
	}
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: userComputer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrTeamRequired) {
		t.Fatalf("user computer err=%v", err)
	}
	cases := []map[string]any{
		{"visibility": "private"},
		{"visibility": 1},
		{"visibility": "members"},
		{"visibility": "members", "member_ids": []string{memberID}},
		{"visibility": "members", "member_ids": []string{"not-a-member"}},
		{"visibility": "members", "member_ids": make([]string, 101)},
		{"visibility": "team", "reason": strings.Repeat("x", 501)},
	}
	for _, payload := range cases {
		if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: payload}); !errors.Is(err, approval.ErrPayloadInvalid) {
			t.Fatalf("payload %v err=%v", payload, err)
		}
	}
	noTeams := approval.NewService(approval.Options{Computers: computerService, Teams: nil, Grants: grant.New()})
	if _, err := noTeams.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "members", "member_ids": []string{ownerID}}}); !errors.Is(err, approval.ErrTeamRequired) {
		t.Fatalf("nil teams err=%v", err)
	}
}

func TestE2ECreateMultiStepAndUnsupported(t *testing.T) {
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
	version := 3
	activate := func(steps []approval.FlowStep) {
		flow := &approval.Flow{ID: approval.NewFlowID(), Slug: "computer.share.team", Name: "team", Version: version, TargetType: "computer", RequestType: "share", Action: "grant", Scope: "team", TeamID: teamID, Steps: steps}
		version++
		if err := flowStore.Activate(context.Background(), flow); err != nil {
			t.Fatalf("activate: %v", err)
		}
	}
	computer := createComputer(t, computerService, memberID, teamID, "multi-create")
	activate([]approval.FlowStep{{StepNo: 1, Name: "one", ApproverType: "team_owner", Mode: "any", RequiredCount: 1}, {StepNo: 2, Name: "two", ApproverType: "team_owner", Mode: "any", RequiredCount: 1}})
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrApproverUnsupported) {
		t.Fatalf("multi-step create err=%v", err)
	}
	activate([]approval.FlowStep{{StepNo: 1, Name: "user", ApproverType: "user", ApproverID: ownerID, Mode: "any", RequiredCount: 1}})
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrApproverUnsupported) {
		t.Fatalf("user approver create err=%v", err)
	}
	activate([]approval.FlowStep{{StepNo: 1, Name: "all", ApproverType: "team_owner", Mode: "all", RequiredCount: 2}})
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrNoApprovers) {
		t.Fatalf("all capacity create err=%v", err)
	}
}

func TestE2EStoreErrorsAndActivate(t *testing.T) {
	_ = testEnvironment(t)
	store := approval.NewModelRequestStore()
	flowStore := approval.NewModelFlowStore()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.Create(ctx, &approval.ApprovalRequest{ID: "x"}); err == nil {
		t.Fatal("canceled create must fail")
	}
	if err := store.Delete(ctx, "x"); err == nil {
		t.Fatal("canceled delete must fail")
	}
	if _, err := store.Get(ctx, "x"); err == nil {
		t.Fatal("canceled get must fail")
	}
	if _, _, err := store.List(ctx, approval.RequestFilter{}); err == nil {
		t.Fatal("canceled list must fail")
	}
	if _, err := store.ListDue(ctx, time.Now(), 1); err == nil {
		t.Fatal("canceled list due must fail")
	}
	if _, err := store.UpdateWhere(ctx, approval.RequestWhere{ID: "x"}, maps.MapStrAny{"status": "approved"}); err == nil {
		t.Fatal("canceled update must fail")
	}
	if _, err := store.Get(context.Background(), ""); !errors.Is(err, approval.ErrNotFound) {
		t.Fatalf("empty get err=%v", err)
	}
	if err := flowStore.Activate(ctx, &approval.Flow{}); err == nil {
		t.Fatal("canceled activate must fail")
	}
	if err := flowStore.Activate(context.Background(), nil); !errors.Is(err, approval.ErrFlowInvalid) {
		t.Fatalf("nil activate err=%v", err)
	}
	if _, err := flowStore.ResolveActive(ctx, approval.FlowKey{}, ""); err == nil {
		t.Fatal("canceled resolve must fail")
	}
	if err := store.Create(context.Background(), nil); !errors.Is(err, approval.ErrInvalid) {
		t.Fatalf("nil create err=%v", err)
	}
}

func TestE2ECanceledContextsAndCorruptPayload(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	store := approval.NewModelRequestStore()
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "canceled")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.Get(ctx, approval.Actor{UserID: memberID}, dto.ID); err == nil {
		t.Fatal("canceled get must fail")
	}
	if _, err := service.List(ctx, approval.Actor{UserID: memberID}, approval.RequestFilter{}); err == nil {
		t.Fatal("canceled list must fail")
	}
	if _, err := service.Create(ctx, approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); err == nil {
		t.Fatal("canceled create must fail")
	}
	if _, err := service.Decide(ctx, approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); err == nil {
		t.Fatal("canceled decide must fail")
	}
	if _, err := service.Cancel(ctx, approval.Actor{UserID: memberID}, dto.ID, ""); err == nil {
		t.Fatal("canceled cancel must fail")
	}
	if _, err := service.ExpireDue(ctx, time.Now(), 10); err == nil {
		t.Fatal("canceled expire must fail")
	}
	if _, err := service.RepairFinalization(ctx, time.Now(), 10); err == nil {
		t.Fatal("canceled repair must fail")
	}
	if err := service.Bootstrap(ctx); err == nil {
		t.Fatal("canceled bootstrap must fail")
	}

	// Corrupt the frozen payload after creation: finalization must fail and
	// roll back to pending rather than leave an approved request.
	raw, err := store.Get(context.Background(), dto.ID)
	if err != nil {
		t.Fatalf("get pending: %v", err)
	}
	affected, err := store.UpdateWhere(context.Background(), approval.RequestWhere{ID: raw.ID, Status: approval.StatusPending, Revision: intPtrTest(raw.Revision)}, maps.MapStrAny{"payload": map[string]any{"visibility": "private"}})
	if err != nil || affected != 1 {
		t.Fatalf("corrupt payload affected=%d err=%v", affected, err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrInvalid) {
		t.Fatalf("corrupt payload err=%v", err)
	}
	pending, err := service.Get(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, dto.ID)
	if err != nil || pending.Status != approval.StatusPending {
		t.Fatalf("corrupt payload state: %+v err=%v", pending, err)
	}
}

func TestE2ESweeperTicksAndFlowActivateDuplicate(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	service.RunSweeper(ctx, time.Millisecond)

	flowStore := approval.NewModelFlowStore()
	flow := &approval.Flow{ID: approval.NewFlowID(), Slug: "computer.share.dup", Name: "dup", Version: 1, TargetType: "computer", RequestType: "share", Action: "grant", Scope: "team", TeamID: teamID, Steps: []approval.FlowStep{{StepNo: 1, Name: "owner", ApproverType: "team_owner", Mode: "any", RequiredCount: 1}}}
	if err := flowStore.Activate(context.Background(), flow); err != nil {
		t.Fatalf("activate first: %v", err)
	}
	duplicate := *flow
	duplicate.ID = approval.NewFlowID()
	if err := flowStore.Activate(context.Background(), &duplicate); err == nil {
		t.Fatal("duplicate flow version must fail")
	}
	active, err := flowStore.ResolveActive(context.Background(), approval.FlowKey{TargetType: "computer", RequestType: "share", Action: "grant"}, teamID)
	if err != nil || active.ID != flow.ID {
		t.Fatalf("old active should be restored: %+v err=%v", active, err)
	}
}

type errorRequestStore struct {
	inner    approval.RequestStore
	failGet  bool
	failList bool
	failDue  bool
	failUpd  bool
	failNew  bool
}

func (s *errorRequestStore) Create(ctx context.Context, task *approval.ApprovalRequest) error {
	if s.failNew {
		return errors.New("create store failure")
	}
	return s.inner.Create(ctx, task)
}
func (s *errorRequestStore) Get(ctx context.Context, id string) (*approval.ApprovalRequest, error) {
	if s.failGet {
		return nil, errors.New("get store failure")
	}
	return s.inner.Get(ctx, id)
}
func (s *errorRequestStore) List(ctx context.Context, filter approval.RequestFilter) ([]*approval.ApprovalRequest, int, error) {
	if s.failList {
		return nil, 0, errors.New("list store failure")
	}
	return s.inner.List(ctx, filter)
}
func (s *errorRequestStore) ListDue(ctx context.Context, now time.Time, limit int) ([]*approval.ApprovalRequest, error) {
	if s.failDue {
		return nil, errors.New("due store failure")
	}
	return s.inner.ListDue(ctx, now, limit)
}
func (s *errorRequestStore) UpdateWhere(ctx context.Context, where approval.RequestWhere, row maps.MapStrAny) (int, error) {
	if s.failUpd {
		return 0, errors.New("update store failure")
	}
	return s.inner.UpdateWhere(ctx, where, row)
}
func (s *errorRequestStore) Delete(ctx context.Context, id string) error {
	return s.inner.Delete(ctx, id)
}

func TestE2EStoreErrorBranches(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	base := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := base.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "store-errors")
	req := approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}
	store := approval.NewModelRequestStore()

	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New(), Requests: &errorRequestStore{inner: store, failList: true}})
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, req); err == nil {
		t.Fatal("create list error must fail")
	}
	if _, err := service.List(context.Background(), approval.Actor{UserID: memberID}, approval.RequestFilter{}); err == nil {
		t.Fatal("list error must fail")
	}
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap with list-error store: %v", err)
	}
	service = approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New(), Requests: &errorRequestStore{inner: store, failNew: true}})
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, req); err == nil {
		t.Fatal("create store error must fail")
	}
	service = approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New(), Requests: &errorRequestStore{inner: store, failGet: true}})
	if _, err := service.Get(context.Background(), approval.Actor{UserID: memberID}, "x"); err == nil {
		t.Fatal("get error must fail")
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID}, "x", approval.DecisionRequest{Decision: "approve"}); err == nil {
		t.Fatal("decide get error must fail")
	}
	if _, err := service.Cancel(context.Background(), approval.Actor{UserID: memberID}, "x", ""); err == nil {
		t.Fatal("cancel get error must fail")
	}
	dueService := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New(), Requests: &errorRequestStore{inner: store, failDue: true}})
	if _, err := dueService.ExpireDue(context.Background(), time.Now(), 1); err == nil {
		t.Fatal("expire list due error must fail")
	}
	repairService := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New(), Requests: &errorRequestStore{inner: store, failList: true}})
	if _, err := repairService.RepairFinalization(context.Background(), time.Now(), 1); err == nil {
		t.Fatal("repair list error must fail")
	}
	dto, err := base.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, req)
	if err != nil {
		t.Fatalf("base create: %v", err)
	}
	service = approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New(), Requests: &errorRequestStore{inner: store, failUpd: true}})
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); err == nil {
		t.Fatal("decide update error must fail")
	}
}

func TestE2EAuditApprovedFinalizations(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grants})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, ownerID, teamID, "audit")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil || dto.Status != approval.StatusApproved {
		t.Fatalf("auto approved: %+v err=%v", dto, err)
	}
	issues, err := service.AuditApprovedFinalizations(context.Background(), 10)
	if err != nil || len(issues) != 0 {
		t.Fatalf("audit clean: %+v err=%v", issues, err)
	}
	// Revoke the projection and assert that audit reports it.
	list, err := grants.List(context.Background(), grant.Filter{ResourceType: grant.ResourceComputer, ResourceID: computer.ID, Pagination: commontypes.Pagination{Page: 1, PageSize: 10}})
	if err != nil || len(list.Data) == 0 {
		t.Fatalf("list grants: %+v err=%v", list, err)
	}
	for _, item := range list.Data {
		if _, err := grants.Revoke(context.Background(), item.ID, "test", "audit"); err != nil {
			t.Fatalf("revoke: %v", err)
		}
	}
	issues, err = service.AuditApprovedFinalizations(context.Background(), 10)
	if err != nil || len(issues) == 0 {
		t.Fatalf("audit should report missing grant: %+v err=%v", issues, err)
	}
	// Remove the final approve history and assert the history audit path.
	store := approval.NewModelRequestStore()
	raw, err := store.Get(context.Background(), dto.ID)
	if err != nil {
		t.Fatalf("get approved: %v", err)
	}
	affected, err := store.UpdateWhere(context.Background(), approval.RequestWhere{ID: raw.ID, Status: approval.StatusApproved, Revision: intPtrTest(raw.Revision)}, maps.MapStrAny{"history": []approval.HistoryEntry{}})
	if err != nil || affected != 1 {
		t.Fatalf("clear history affected=%d err=%v", affected, err)
	}
	issues, err = service.AuditApprovedFinalizations(context.Background(), 10)
	if err != nil || len(issues) == 0 {
		t.Fatalf("audit should report missing history: %+v err=%v", issues, err)
	}
}

func TestE2EAuditWithoutReader(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	base := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := base.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, ownerID, teamID, "audit-nil")
	if _, err := base.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); err != nil {
		t.Fatalf("create: %v", err)
	}
	writer := &failingGrantWriter{inner: grant.New()}
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: writer, Requests: approval.NewModelRequestStore()})
	issues, err := service.AuditApprovedFinalizations(context.Background(), 10)
	if err != nil || issues == nil {
		t.Fatalf("audit without reader: %+v err=%v", issues, err)
	}
}

func TestE2EAuditIssueBranches(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grants})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	computer := createComputer(t, computerService, ownerID, teamID, "audit-issues")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil || dto.Status != approval.StatusApproved {
		t.Fatalf("create: %+v err=%v", dto, err)
	}
	store := approval.NewModelRequestStore()
	raw, err := store.Get(context.Background(), dto.ID)
	if err != nil {
		t.Fatalf("reload request: %v", err)
	}
	if _, err := store.UpdateWhere(context.Background(), approval.RequestWhere{ID: raw.ID, Status: approval.StatusApproved, Revision: intPtrTest(raw.Revision)}, maps.MapStrAny{"target_id": "missing-" + uniqueSuffix()}); err != nil {
		t.Fatalf("corrupt target: %v", err)
	}
	if issues, err := service.AuditApprovedFinalizations(context.Background(), 100); err != nil || len(issues) == 0 {
		t.Fatalf("missing target audit: %+v err=%v", issues, err)
	}
	raw, err = store.Get(context.Background(), dto.ID)
	if err != nil {
		t.Fatalf("reload request: %v", err)
	}
	// restore target and corrupt payload
	computer2 := createComputer(t, computerService, ownerID, teamID, "audit-issues-2")
	affected, err := store.UpdateWhere(context.Background(), approval.RequestWhere{ID: raw.ID, Status: approval.StatusApproved, Revision: intPtrTest(raw.Revision)}, maps.MapStrAny{"target_id": computer2.ID, "payload": map[string]any{"visibility": "bad"}})
	if err != nil || affected != 1 {
		t.Fatalf("corrupt payload affected=%d err=%v", affected, err)
	}
	if issues, err := service.AuditApprovedFinalizations(context.Background(), 100); err != nil || len(issues) == 0 {
		t.Fatalf("bad payload audit: %+v err=%v", issues, err)
	}
}

func TestE2ERepairLimitAndAuditLimit(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	_ = createTeam(t, provider, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	service := approval.NewService(approval.Options{Computers: computerService, Teams: &testTeamDirectory{provider: provider}, Grants: grant.New()})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	// No stale claims with a zero limit: default limit is used.
	if n, err := service.RepairFinalization(context.Background(), time.Now(), 0); err != nil || n != 0 {
		t.Fatalf("repair zero limit n=%d err=%v", n, err)
	}
	// No approved requests in a fresh query with a zero limit.
	if issues, err := service.AuditApprovedFinalizations(context.Background(), 0); err != nil || issues == nil {
		t.Fatalf("audit zero limit: %+v err=%v", issues, err)
	}
}
