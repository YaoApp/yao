package approval

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	computertypes "github.com/yaoapp/yao/modules/computer/types"
)

func TestValidateFlowCases(t *testing.T) {
	valid := func() *Flow {
		return &Flow{Slug: "computer.share", Name: "Computer share", Version: 1, TargetType: "computer", RequestType: "share", Action: "grant", Scope: "system", Steps: []FlowStep{{StepNo: 1, Name: "Owner", ApproverType: "team_owner", Mode: "any", RequiredCount: 1}}}
	}
	if err := ValidateFlow(valid()); err != nil {
		t.Fatalf("valid flow: %v", err)
	}
	cases := []struct {
		name string
		edit func(*Flow)
	}{
		{"nil", nil},
		{"slug", func(f *Flow) { f.Slug = "" }},
		{"version", func(f *Flow) { f.Version = 0 }},
		{"name", func(f *Flow) { f.Name = "" }},
		{"system-team", func(f *Flow) { f.TeamID = "team" }},
		{"team-empty", func(f *Flow) { f.Scope = "team" }},
		{"user-scope", func(f *Flow) { f.Scope = "user" }},
		{"bad-scope", func(f *Flow) { f.Scope = "bad" }},
		{"bad-target", func(f *Flow) { f.TargetType = "vault" }},
		{"negative-ttl", func(f *Flow) { v := -1; f.ExpiresIn = &v }},
		{"empty-steps", func(f *Flow) { f.Steps = nil }},
		{"step-number", func(f *Flow) { f.Steps[0].StepNo = 2 }},
		{"step-name", func(f *Flow) { f.Steps[0].Name = "" }},
		{"team-owner-id", func(f *Flow) { f.Steps[0].ApproverID = "x" }},
		{"user-id", func(f *Flow) { f.Steps[0].ApproverType = "user"; f.Steps[0].ApproverID = "" }},
		{"role-id", func(f *Flow) { f.Steps[0].ApproverType = "role"; f.Steps[0].ApproverID = "" }},
		{"bad-approver", func(f *Flow) { f.Steps[0].ApproverType = "bad" }},
		{"bad-mode", func(f *Flow) { f.Steps[0].Mode = "bad" }},
		{"required", func(f *Flow) { f.Steps[0].RequiredCount = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.edit == nil {
				if err := ValidateFlow(nil); !errors.Is(err, ErrFlowInvalid) {
					t.Fatalf("nil err=%v", err)
				}
				return
			}
			flow := valid()
			tc.edit(flow)
			if err := ValidateFlow(flow); !errors.Is(err, ErrFlowInvalid) {
				t.Fatalf("edit %s err=%v", tc.name, err)
			}
		})
	}
	teamFlow := valid()
	teamFlow.Scope = "team"
	teamFlow.TeamID = "team_x"
	if err := ValidateFlow(teamFlow); err != nil {
		t.Fatalf("team flow: %v", err)
	}
}

func TestNormalizeAndSnapshotFlow(t *testing.T) {
	flow := &Flow{Steps: []FlowStep{{}}}
	NormalizeFlow(flow)
	if flow.Version != 1 || flow.Status != FlowStatusDraft || flow.Scope != ScopeSystem || flow.Steps[0].Mode != ModeAny || flow.Steps[0].RequiredCount != 1 {
		t.Fatalf("normalize: %+v", flow)
	}
	flow.Slug = " computer.share "
	flow.TeamID = " team "
	NormalizeFlow(flow)
	if flow.Slug != "computer.share" || flow.TeamID != "team" {
		t.Fatalf("trim normalize: %+v", flow)
	}
	ttl := 60
	flow.ExpiresIn = &ttl
	flow.Metadata = map[string]any{"a": 1}
	snapshot := SnapshotFlow(flow)
	if snapshot.Status != "" || snapshot.TeamID != "" || *snapshot.ExpiresIn != 60 || snapshot.Metadata["a"] != 1 {
		t.Fatalf("snapshot: %+v", snapshot)
	}
	if SnapshotFlow(nil) != nil {
		t.Fatal("nil snapshot")
	}
}

func TestBuildDTOAndVisibility(t *testing.T) {
	now := time.Now().UTC()
	task := &ApprovalRequest{
		ID: "apr_x", TeamID: "team_x", CurrentStep: 1, History: []HistoryEntry{
			{Decision: DecisionApprove, Reason: "ignored"},
			{Decision: DecisionReject, Reason: "no"},
		},
		Flow: &Flow{Steps: []FlowStep{{Name: "Owner"}}}, Payload: nil,
		CreatedAt: now, UpdatedAt: now,
	}
	dto := buildDTO(task, "Mac Studio")
	if dto == nil || dto.TeamID == nil || *dto.TeamID != "team_x" || dto.DecisionReason != "no" || dto.Payload == nil || dto.TargetName != "Mac Studio" {
		t.Fatalf("dto: %+v", dto)
	}
	if buildDTO(nil, "") != nil {
		t.Fatal("nil dto")
	}
	if !canView(task, Actor{UserID: "team_x", IsAdmin: true}) || !canView(&ApprovalRequest{RequestedBy: "u"}, Actor{UserID: "u"}) {
		t.Fatal("view should be allowed")
	}
	if canView(nil, Actor{UserID: "u"}) || canView(task, Actor{}) {
		t.Fatal("view should be denied")
	}
	if !shareVisibilityOK(map[string]any{"visibility": "team"}) {
		t.Fatal("team visibility")
	}
	if _, err := shareVisibility(map[string]any{"visibility": "private"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("private err=%v", err)
	}
}

func shareVisibilityOK(payload map[string]any) bool {
	value, err := shareVisibility(payload)
	return err == nil && value == "team"
}

func TestPayloadAndTargets(t *testing.T) {
	if err := validateCreateShape(CreateRequest{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("shape err=%v", err)
	}
	if err := validateCreateShape(CreateRequest{TargetType: "computer", TargetID: "x", RequestType: "share", Action: "grant"}); err != nil {
		t.Fatalf("shape valid err=%v", err)
	}
	if _, err := grantTargets(map[string]any{"visibility": "team"}, &computertypes.Computer{ID: "cmp_x", TeamID: "team_x"}); err != nil {
		t.Fatalf("team targets: %v", err)
	}
	targets, err := grantTargets(map[string]any{"visibility": "members", "member_ids": []string{"u1", "u1"}}, &computertypes.Computer{ID: "cmp_x", TeamID: "team_x"})
	if err != nil || len(targets) != 1 || targets[0].SubjectID != "u1" {
		t.Fatalf("member targets: %+v err=%v", targets, err)
	}
	if _, err := grantTargets(map[string]any{"visibility": "members"}, &computertypes.Computer{ID: "cmp_x", TeamID: "t"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty members err=%v", err)
	}
	if _, err := grantTargets(map[string]any{"visibility": "bad"}, &computertypes.Computer{ID: "cmp_x", TeamID: "t"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad visibility err=%v", err)
	}
}

func TestRawHelpers(t *testing.T) {
	var flow Flow
	if err := decodeJSON(`{"slug":"x"}`, &flow); err != nil || flow.Slug != "x" {
		t.Fatalf("decode string: %+v %v", flow, err)
	}
	if err := decodeJSON([]byte(`{"slug":"y"}`), &flow); err != nil || flow.Slug != "y" {
		t.Fatalf("decode bytes: %+v %v", flow, err)
	}
	if err := decodeJSON(nil, &flow); err != nil {
		t.Fatalf("decode nil: %v", err)
	}
	if got := stringSliceField([]string{"a"}); len(got) != 1 {
		t.Fatalf("string slice: %v", got)
	}
	if got := stringSliceField([]any{"a", nil}); len(got) != 1 {
		t.Fatalf("any slice: %v", got)
	}
	if got := stringSliceField(`["a"]`); len(got) != 1 {
		t.Fatalf("json slice: %v", got)
	}
	if got := mapField(`{"a":1}`); got["a"].(float64) != 1 {
		t.Fatalf("map: %v", got)
	}
	if got := timeField("2026-01-02T03:04:05Z"); got == nil {
		t.Fatal("time")
	}
	if timeField(123) != nil || timeField(nil) != nil {
		t.Fatal("invalid time")
	}
	if stringField(map[string]any{"a": 1}, "a") != "1" {
		t.Fatal("string field")
	}
	if intField(map[string]any{"a": int64(2)}, "a") != 2 || intField(map[string]any{"a": 2.5}, "a") != 2 || intField(map[string]any{"a": "3"}, "a") != 3 {
		t.Fatal("int field")
	}
	if nullableText("") != nil || nullableText("x") != "x" || nullableInt(nil) != nil || nullableTime(nil) != nil {
		t.Fatal("nullable helpers")
	}
	if pendingKey("computer", "x", "share", "grant") == pendingKey("computer", "x", "share", "delete") {
		t.Fatal("pending key must include action")
	}
	if !isUniqueErr(errors.New("UNIQUE constraint failed")) || !isUniqueErr(errors.New("duplicate key")) || isUniqueErr(nil) {
		t.Fatal("unique error")
	}
	if currentStep(nil).Name != "" || stepName(nil) != "Approval" {
		t.Fatal("step helpers")
	}
	if uniqueStrings([]string{" a ", "a", ""})[0] != "a" {
		t.Fatal("unique strings")
	}
	if cloneMap(nil) == nil || cloneMap(map[string]any{"a": 1})["a"] != 1 {
		t.Fatal("clone map")
	}
	if ids := (defaultIDs{}); ids.ApprovalID() == "" || ids.FlowID() == "" {
		t.Fatal("default IDs")
	}
	approvalID := NewApprovalID()
	flowID := NewFlowID()
	if len(approvalID) != 32 || approvalID[:4] != "apr_" || len(flowID) != 32 || flowID[:4] != "flw_" {
		t.Fatalf("IDs: %q %q", approvalID, flowID)
	}
}

func TestServiceDefaultsAndEvent(t *testing.T) {
	service := NewService(Options{})
	if service == nil || service.nowTime().IsZero() {
		t.Fatal("service defaults")
	}
	if err := service.ready(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ready err=%v", err)
	}
	service.publish(context.Background(), EventTypeRequested, &ApprovalRequest{ID: "apr_x"}, "")
	defaultEventPublisher{}.Publish(context.Background(), EventTypeRequested, map[string]any{})
	if eventPayload(nil, "") == nil || eventPayload(&ApprovalRequest{ID: "apr_x", TeamID: "t", DecidedBy: "u"}, "why")["reason"] != "why" {
		t.Fatal("event payload")
	}
	handler := &approvalEventHandler{}
	handler.Handle(context.Background(), nil, nil)
	if err := handler.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if !strings.Contains(strings.Join([]string{"a"}, ""), "a") {
		t.Fatal("unreachable")
	}
}

type stubTeamDirectory struct {
	owner    string
	ownerErr error
	isOwner  bool
	member   bool
}

func (d stubTeamDirectory) IsTeamOwner(ctx context.Context, teamID, userID string) (bool, error) {
	return d.isOwner, nil
}
func (d stubTeamDirectory) TeamOwnerID(ctx context.Context, teamID string) (string, error) {
	return d.owner, d.ownerErr
}
func (d stubTeamDirectory) IsTeamMember(ctx context.Context, teamID, userID string) (bool, error) {
	return d.member, nil
}

func TestResolveApprovers(t *testing.T) {
	ctx := context.Background()
	step := FlowStep{ApproverType: ApproverTeamOwner, Mode: ModeAny, RequiredCount: 1}
	if _, err := resolveStepApprovers(ctx, nil, "team", step, "u"); !errors.Is(err, ErrNoApprovers) {
		t.Fatalf("nil dir err=%v", err)
	}
	if _, err := resolveStepApprovers(ctx, stubTeamDirectory{}, "", step, "u"); !errors.Is(err, ErrTeamRequired) {
		t.Fatalf("empty team err=%v", err)
	}
	if _, err := resolveStepApprovers(ctx, stubTeamDirectory{}, "team", step, "u"); !errors.Is(err, ErrNoApprovers) {
		t.Fatalf("empty owner err=%v", err)
	}
	if _, err := resolveStepApprovers(ctx, stubTeamDirectory{ownerErr: errors.New("db")}, "team", step, "u"); !errors.Is(err, ErrNoApprovers) {
		t.Fatalf("owner error err=%v", err)
	}
	resolved, err := resolveStepApprovers(ctx, stubTeamDirectory{owner: "u"}, "team", step, "u")
	if err != nil || !resolved.Auto || len(resolved.Approvers) != 1 {
		t.Fatalf("self resolved: %+v err=%v", resolved, err)
	}
	for _, typ := range []string{ApproverUser, ApproverRole, "bad"} {
		step.ApproverType = typ
		if _, err := resolveStepApprovers(ctx, stubTeamDirectory{owner: "u"}, "team", step, "x"); !errors.Is(err, ErrApproverUnsupported) {
			t.Fatalf("%s err=%v", typ, err)
		}
	}
	if err := validateStepCapacity(FlowStep{Mode: ModeAll, RequiredCount: 2}, []string{"a"}); !errors.Is(err, ErrNoApprovers) {
		t.Fatalf("capacity err=%v", err)
	}
	if err := validateStepCapacity(FlowStep{Mode: ModeAny, RequiredCount: 2}, []string{"a"}); err != nil {
		t.Fatalf("any capacity err=%v", err)
	}
}

type stubFlowStore struct {
	resolve *Flow
	err     error
	calls   int
}

func (s *stubFlowStore) ResolveActive(ctx context.Context, key FlowKey, teamID string) (*Flow, error) {
	s.calls++
	return s.resolve, s.err
}
func (s *stubFlowStore) Activate(ctx context.Context, flow *Flow) error {
	s.calls++
	return s.err
}

func TestEnsureDefaultFlowsBranches(t *testing.T) {
	ctx := context.Background()
	if err := EnsureDefaultFlows(ctx, nil); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("nil store err=%v", err)
	}
	active := &stubFlowStore{resolve: &Flow{ID: "flw_x"}}
	if err := EnsureDefaultFlows(ctx, active); err != nil {
		t.Fatalf("active err=%v", err)
	}
	failing := &stubFlowStore{err: errors.New("boom")}
	if err := EnsureDefaultFlows(ctx, failing); err == nil {
		t.Fatal("failing resolve must fail")
	}
	missing := &stubFlowStore{err: ErrFlowNotFound}
	if err := EnsureDefaultFlows(ctx, missing); err == nil {
		t.Fatal("failing activate must fail")
	}
}

func TestServiceNilBranches(t *testing.T) {
	var service *Service
	if service.nowTime().IsZero() {
		t.Fatal("nil service now")
	}
	service.lock("x")()
	if err := (&Service{}).Bootstrap(context.Background()); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("bootstrap err=%v", err)
	}
	service = New()
	if service == nil {
		t.Fatal("New returned nil")
	}
	if err := service.ready(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ready without stores err=%v", err)
	}
	if NewModelFlowStore() != nil || NewModelRequestStore() != nil {
		t.Fatal("model stores must be nil without a loaded model")
	}
	service.publish(context.Background(), EventTypeRequested, nil, "")
	(&Service{}).publish(context.Background(), EventTypeRequested, nil, "")
}

func TestMoreRawHelpers(t *testing.T) {
	if err := decodeJSON("{", &Flow{}); err == nil {
		t.Fatal("invalid JSON must fail")
	}
	if got := stringSliceField("{bad}"); len(got) != 0 {
		t.Fatalf("bad slice: %v", got)
	}
	if got := mapField(make(chan int)); len(got) != 0 {
		t.Fatalf("bad map: %v", got)
	}
	if intField(map[string]interface{}{"x": 1}, "missing") != 0 || intField(map[string]interface{}{"x": "bad"}, "x") != 0 {
		t.Fatal("int fallback")
	}
	if timeField("2026-01-02 03:04:05") == nil {
		t.Fatal("sql time")
	}
	row := requestFromRow(map[string]interface{}{"id": "apr_x", "current_approvers": nil, "history": nil, "flow": nil})
	if row.ID != "apr_x" || row.CurrentApprovers == nil || row.History == nil {
		t.Fatalf("request row: %+v", row)
	}
	if flowValue(nil) != nil {
		t.Fatal("nil flow value")
	}
	if shareVisibilityOK(map[string]any{"visibility": 1}) {
		t.Fatal("invalid visibility type")
	}
	if _, err := grantTargets(map[string]any{"visibility": "team"}, nil); !errors.Is(err, ErrComputerNotFound) {
		t.Fatalf("nil computer err=%v", err)
	}
	if got := fallbackID(14, 1); len(got) != 28 {
		t.Fatalf("fallback ID length: %d", len(got))
	}
	storeless := &Service{requests: &requestModelStore{}}
	storeless.clearClaimBestEffort(context.Background(), &ApprovalRequest{ID: "apr_x"}, 1)
}

func TestAuditAndRepairHelpers(t *testing.T) {
	if !hasFinalApprove([]HistoryEntry{{Decision: DecisionReject}, {Decision: DecisionApprove}}) {
		t.Fatal("final approve")
	}
	if hasFinalApprove(nil) || hasFinalApprove([]HistoryEntry{{Decision: DecisionReject}}) {
		t.Fatal("no final approve")
	}
	if subjectUserID(grantTarget{SubjectType: "user", SubjectID: "u"}) != "u" || subjectUserID(grantTarget{SubjectType: "team", SubjectID: "t"}) != "" {
		t.Fatal("subject user")
	}
	if subjectTeamID(grantTarget{SubjectType: "team", SubjectID: "t"}) != "t" || subjectTeamID(grantTarget{SubjectType: "user", SubjectID: "u"}) != "" {
		t.Fatal("subject team")
	}
}

func TestNilModelStores(t *testing.T) {
	ctx := context.Background()
	flowStore := &flowModelStore{}
	if _, err := flowStore.ResolveActive(ctx, FlowKey{}, ""); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("flow resolve nil model err=%v", err)
	}
	if err := flowStore.Activate(ctx, &Flow{Slug: "x", Name: "x", Version: 1, Scope: "system", TargetType: "computer", RequestType: "share", Action: "grant", Steps: []FlowStep{{StepNo: 1, Name: "owner", ApproverType: "team_owner", Mode: "any", RequiredCount: 1}}}); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("flow activate nil model err=%v", err)
	}
	requestStore := &requestModelStore{}
	if err := requestStore.Create(ctx, &ApprovalRequest{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("request create nil model err=%v", err)
	}
	if _, err := requestStore.Get(ctx, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("request get nil model err=%v", err)
	}
	if _, _, err := requestStore.List(ctx, RequestFilter{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("request list nil model err=%v", err)
	}
	if _, err := requestStore.ListDue(ctx, time.Now(), 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("request due nil model err=%v", err)
	}
	if _, err := requestStore.UpdateWhere(ctx, RequestWhere{ID: "x"}, map[string]interface{}{"status": "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("request update nil model err=%v", err)
	}
	if err := requestStore.Delete(ctx, "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("request delete nil model err=%v", err)
	}
}

type stubComputerReader struct {
	items map[string]*computertypes.Computer
	err   error
	calls int
}

func (r *stubComputerReader) Get(_ context.Context, id string) (*computertypes.Computer, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	return r.items[id], nil
}

func (r *stubComputerReader) SetVisibility(_ context.Context, id, visibility string) (*computertypes.Computer, error) {
	return r.Get(context.Background(), id)
}

func TestTargetNameResolution(t *testing.T) {
	reader := &stubComputerReader{items: map[string]*computertypes.Computer{
		"cmp_1": {ID: "cmp_1", Name: "Mac Studio"},
	}}
	service := &Service{computers: reader}
	ctx := context.Background()
	task := &ApprovalRequest{TargetType: TargetTypeComputer, TargetID: "cmp_1"}
	if got := service.targetName(ctx, task); got != "Mac Studio" {
		t.Fatalf("target name: %q", got)
	}
	names := service.targetNames(ctx, []*ApprovalRequest{
		task, task,
		{TargetType: TargetTypeComputer, TargetID: "cmp_1"},
		{TargetType: TargetTypeComputer, TargetID: "missing"},
		{TargetType: "vault", TargetID: "cmp_1"},
	})
	if names["cmp_1"] != "Mac Studio" {
		t.Fatalf("names: %+v", names)
	}
	if reader.calls != 3 {
		t.Fatalf("expected one lookup per unique computer target including missing, got %d", reader.calls)
	}
	if got := service.targetName(ctx, nil); got != "" {
		t.Fatalf("nil target name: %q", got)
	}
	if got := service.targetName(ctx, &ApprovalRequest{TargetType: "vault", TargetID: "cmp_1"}); got != "" {
		t.Fatalf("unsupported target name: %q", got)
	}
	failing := &Service{computers: &stubComputerReader{err: errors.New("deleted")}}
	if got := failing.targetName(ctx, task); got != "" {
		t.Fatalf("deleted target name: %q", got)
	}
	if got := (&Service{}).targetName(ctx, task); got != "" {
		t.Fatalf("missing reader target name: %q", got)
	}
}
