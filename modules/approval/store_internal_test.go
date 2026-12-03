package approval

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
)

type fakeStoreModel struct {
	rows        []maps.MapStr
	find        maps.MapStr
	getErr      error
	findErr     error
	insertErr   error
	updateErr   error
	updateWhere int
	inserted    bool
	deleted     bool
	updated     bool
}

func (f *fakeStoreModel) Get(model.QueryParam) ([]maps.MapStr, error) { return f.rows, f.getErr }
func (f *fakeStoreModel) Find(interface{}, model.QueryParam) (maps.MapStr, error) {
	return f.find, f.findErr
}
func (f *fakeStoreModel) Insert([]string, [][]interface{}) error {
	f.inserted = true
	return f.insertErr
}
func (f *fakeStoreModel) Update(interface{}, maps.MapStrAny) error {
	f.updated = true
	return f.updateErr
}
func (f *fakeStoreModel) UpdateWhere(model.QueryParam, maps.MapStrAny) (int, error) {
	f.updated = true
	return f.updateWhere, f.updateErr
}
func (f *fakeStoreModel) Delete(interface{}) error { f.deleted = true; return nil }

func TestFlowStoreUnit(t *testing.T) {
	ctx := context.Background()
	flowRow := maps.MapStr{
		"id": "flw_1", "slug": "computer.share", "name": "Share", "version": 1,
		"status": FlowStatusActive, "target_type": TargetTypeComputer,
		"request_type": RequestTypeShare, "action": ActionGrant, "scope": ScopeSystem,
		"steps": `[{"step_no":1,"name":"Owner","approver_type":"team_owner","mode":"any","required_count":1}]`,
	}
	api := &fakeStoreModel{rows: []maps.MapStr{flowRow}, find: flowRow, updateWhere: 1}
	store := &flowModelStore{model: api}
	flow, err := store.ResolveActive(ctx, FlowKey{TargetType: TargetTypeComputer, RequestType: RequestTypeShare, Action: ActionGrant}, "team")
	if err != nil || flow.Slug != "computer.share" || len(flow.Steps) != 1 {
		t.Fatalf("flow=%+v err=%v", flow, err)
	}
	if err := store.Activate(ctx, &Flow{Slug: "x", Name: "X", Version: 1, Scope: ScopeSystem, TargetType: TargetTypeComputer, RequestType: RequestTypeShare, Action: ActionGrant, Steps: []FlowStep{{StepNo: 1, Name: "Owner", ApproverType: ApproverTeamOwner}}}); err != nil || !api.inserted {
		t.Fatalf("activate err=%v", err)
	}
	api.insertErr = errors.New("insert")
	if err := store.Activate(ctx, &Flow{Slug: "x", Name: "X", Version: 1, Scope: ScopeSystem, TargetType: TargetTypeComputer, RequestType: RequestTypeShare, Action: ActionGrant, Steps: []FlowStep{{StepNo: 1, Name: "Owner", ApproverType: ApproverTeamOwner}}}); err == nil {
		t.Fatal("insert error expected")
	}
	api.getErr = errors.New("db")
	if _, err := store.ResolveActive(ctx, FlowKey{TargetType: TargetTypeComputer, RequestType: RequestTypeShare, Action: ActionGrant}, ""); err == nil {
		t.Fatal("get error expected")
	}
}

func TestRequestStoreUnit(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	row := maps.MapStr{
		"id": "apr_1", "target_type": TargetTypeComputer, "target_id": "cmp_1",
		"request_type": RequestTypeShare, "action": ActionGrant, "status": StatusPending,
		"requested_by": "u", "team_id": "team", "flow_slug": "computer.share",
		"flow_version": 1, "current_step": 1, "revision": 1,
		"current_approvers": []string{"owner"}, "history": `[]`, "payload": `{}`,
		"flow": `{}`, "created_at": now, "updated_at": now,
	}
	api := &fakeStoreModel{rows: []maps.MapStr{row}, find: row, updateWhere: 1}
	store := &requestModelStore{model: api}
	if err := store.Create(ctx, &ApprovalRequest{ID: "apr_1", PendingKey: "k"}); err != nil || !api.inserted {
		t.Fatalf("create err=%v", err)
	}
	if got, err := store.Get(ctx, "apr_1"); err != nil || got.ID != "apr_1" {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	if rows, total, err := store.List(ctx, RequestFilter{}); err != nil || total != 1 || len(rows) != 1 {
		t.Fatalf("list rows=%d total=%d err=%v", len(rows), total, err)
	}
	if rows, err := store.ListDue(ctx, now, 10); err != nil || len(rows) != 1 {
		t.Fatalf("due rows=%d err=%v", len(rows), err)
	}
	if n, err := store.UpdateWhere(ctx, RequestWhere{ID: "apr_1", Status: StatusPending}, maps.MapStrAny{"status": StatusApproved}); err != nil || n != 1 {
		t.Fatalf("cas n=%d err=%v", n, err)
	}
	if err := store.Delete(ctx, "apr_1"); err != nil || !api.deleted {
		t.Fatalf("delete err=%v", err)
	}
	api.getErr = errors.New("db")
	if _, _, err := store.List(ctx, RequestFilter{}); err == nil {
		t.Fatal("list error expected")
	}
}

type fakeRequestStore struct {
	tasks     []*ApprovalRequest
	updated   int
	affected  int
	updateErr error
	dueErr    error
	lastGet   *ApprovalRequest
}

func (f *fakeRequestStore) Create(context.Context, *ApprovalRequest) error { return nil }
func (f *fakeRequestStore) Get(context.Context, string) (*ApprovalRequest, error) {
	if len(f.tasks) == 0 {
		return nil, ErrNotFound
	}
	return f.tasks[0], nil
}
func (f *fakeRequestStore) List(context.Context, RequestFilter) ([]*ApprovalRequest, int, error) {
	return f.tasks, len(f.tasks), nil
}
func (f *fakeRequestStore) ListDue(context.Context, time.Time, int) ([]*ApprovalRequest, error) {
	return f.tasks, f.dueErr
}
func (f *fakeRequestStore) UpdateWhere(context.Context, RequestWhere, maps.MapStrAny) (int, error) {
	f.updated++
	if f.updateErr != nil {
		return 0, f.updateErr
	}
	return f.affected, nil
}
func (f *fakeRequestStore) Delete(context.Context, string) error { return nil }

func TestSafeExpireDueUnit(t *testing.T) {
	requests := &fakeRequestStore{tasks: []*ApprovalRequest{{ID: "apr", Status: StatusPending, TargetType: TargetTypeComputer, CurrentStep: 1}}}
	service := &Service{
		requests: requests,
		flows:    &stubFlowStore{resolve: &Flow{ID: "flw"}},
		targets:  map[string]TargetAdapter{TargetTypeComputer: &fakeTargetAdapter{}},
		grants:   &fakeGrantReplacer{},
		now:      func() time.Time { return time.Now().UTC() },
	}
	service.safeExpireDue(context.Background())
	if requests.updated == 0 {
		t.Fatal("safe expire should update due request")
	}
	service.safeExpireDue(context.Background())
	requests.dueErr = errors.New("db")
	service.safeExpireDue(context.Background())
}

type fakeTargetAdapter struct{}

func (f *fakeTargetAdapter) Type() string { return TargetTypeComputer }
func (f *fakeTargetAdapter) Get(context.Context, string) (Target, error) {
	return nil, ErrComputerNotFound
}
func (f *fakeTargetAdapter) Name(context.Context, Target) (string, error)         { return "", nil }
func (f *fakeTargetAdapter) AuthorizeCreate(context.Context, Actor, Target) error { return nil }
func (f *fakeTargetAdapter) AutoApprove(context.Context, Actor, Target) (bool, error) {
	return false, nil
}
func (f *fakeTargetAdapter) ValidateSharePayload(context.Context, Actor, Target, map[string]any) (map[string]any, error) {
	return nil, nil
}
func (f *fakeTargetAdapter) FinalizeShare(context.Context, *ApprovalRequest, Target, GrantWriter) (*FinalizeResult, error) {
	return nil, nil
}
func (f *fakeTargetAdapter) RollbackShare(context.Context, *ApprovalRequest, Target, *FinalizeResult) error {
	return nil
}

func TestCasBranchesUnit(t *testing.T) {
	task := &ApprovalRequest{ID: "apr", Status: StatusPending, Revision: 1}
	store := &fakeRequestStore{tasks: []*ApprovalRequest{task}, affected: 1}
	service := &Service{requests: store}
	if _, err := service.cas(context.Background(), task, RequestWhere{ID: "apr"}, maps.MapStrAny{"status": StatusApproved}); err != nil {
		t.Fatal(err)
	}
	store.affected = 0
	if _, err := service.cas(context.Background(), task, RequestWhere{ID: "apr"}, maps.MapStrAny{"status": StatusApproved}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict err=%v", err)
	}
	store.affected = 0
	store.updateErr = errors.New("db")
	if _, err := service.cas(context.Background(), task, RequestWhere{ID: "apr"}, maps.MapStrAny{"status": StatusApproved}); err == nil {
		t.Fatal("update error expected")
	}
}
