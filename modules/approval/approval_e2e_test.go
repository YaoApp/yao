//go:build e2e

package approval_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/data"
	"github.com/yaoapp/yao/e2e/env"
	"github.com/yaoapp/yao/event"
	eventtypes "github.com/yaoapp/yao/event/types"
	"github.com/yaoapp/yao/modules/approval"
	"github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	"github.com/yaoapp/yao/openapi"
	"github.com/yaoapp/yao/openapi/oauth"
	"github.com/yaoapp/yao/openapi/oauth/types"
)

var (
	sharedEnv *env.Environment
	sharedErr error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedEnv != nil {
		sharedEnv.Close()
	}
	os.Exit(code)
}

func testEnvironment(t *testing.T) *env.Environment {
	t.Helper()
	if sharedEnv == nil {
		sharedEnv, sharedErr = env.NewShared(t)
	}
	if sharedErr != nil {
		t.Fatalf("create E2E environment: %v", sharedErr)
	}
	return sharedEnv
}

type testTeamDirectory struct {
	provider types.UserProvider
}

func (d *testTeamDirectory) IsTeamOwner(ctx context.Context, teamID, userID string) (bool, error) {
	return d.provider.IsTeamOwner(ctx, teamID, userID)
}
func (d *testTeamDirectory) TeamOwnerID(ctx context.Context, teamID string) (string, error) {
	team, err := d.provider.GetTeam(ctx, teamID)
	if err != nil {
		return "", err
	}
	return fmt.Sprint(team["owner_id"]), nil
}
func (d *testTeamDirectory) IsTeamMember(ctx context.Context, teamID, userID string) (bool, error) {
	return d.provider.IsTeamMember(ctx, teamID, userID)
}

func providerOf(t *testing.T) types.UserProvider {
	t.Helper()
	_ = testEnvironment(t)
	service, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || service == nil {
		t.Fatal("OAuth service is not available")
	}
	provider, err := service.GetUserProvider()
	if err != nil {
		t.Fatalf("get user provider: %v", err)
	}
	return provider
}

func uniqueSuffix() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func createUser(t *testing.T, provider types.UserProvider) string {
	t.Helper()
	suffix := uniqueSuffix()
	userData := maps.MapStrAny{
		"preferred_username": "r25_" + suffix,
		"email":              "r25_" + suffix + "@example.com",
		"password":           "TestPass123!",
		"name":               "R25 User " + suffix,
		"status":             "active",
		"role_id":            "user:free",
		"type_id":            "free",
		"email_verified":     true,
	}
	if _, err := provider.CreateUser(context.Background(), userData); err != nil {
		t.Fatalf("create user: %v", err)
	}
	userID, _ := userData["user_id"].(string)
	if userID == "" {
		t.Fatal("created user has no user_id")
	}
	return userID
}

func createTeam(t *testing.T, provider types.UserProvider, ownerID string) string {
	t.Helper()
	suffix := uniqueSuffix()
	teamData := maps.MapStrAny{
		"name":         "R25 Team " + suffix,
		"display_name": "R25 Team " + suffix,
		"owner_id":     ownerID,
		"status":       "active",
		"type":         "corporation",
		"type_id":      "free",
		"role_id":      "team:owner",
	}
	if _, err := provider.CreateTeam(context.Background(), teamData); err != nil {
		t.Fatalf("create team: %v", err)
	}
	teamID, _ := teamData["team_id"].(string)
	if teamID == "" {
		t.Fatal("created team has no team_id")
	}
	return teamID
}

func addMember(t *testing.T, provider types.UserProvider, teamID, userID string) {
	t.Helper()
	memberData := maps.MapStrAny{
		"team_id":     teamID,
		"user_id":     userID,
		"role_id":     "team:member",
		"member_type": "user",
		"status":      "active",
	}
	if _, err := provider.CreateMember(context.Background(), memberData); err != nil {
		t.Fatalf("create member: %v", err)
	}
}

func createComputer(t *testing.T, service *computer.Service, ownerID, teamID, prefix string) *computertypes.Computer {
	t.Helper()
	item, err := service.Create(context.Background(), computertypes.CreateComputerRequest{
		NodeID:       "node-" + prefix + "-" + uniqueSuffix(),
		Name:         prefix,
		ProviderType: "local",
		Scope:        computertypes.ScopeTeam,
		Visibility:   computertypes.VisibilityPrivate,
		Status:       computertypes.StatusOffline,
		UserID:       ownerID,
		TeamID:       teamID,
	})
	if err != nil {
		t.Fatalf("create computer: %v", err)
	}
	return item
}

func newApprovalService(t *testing.T, provider types.UserProvider, computerService *computer.Service, grants *grant.Service) (*approval.Service, *testTeamDirectory) {
	t.Helper()
	directory := &testTeamDirectory{provider: provider}
	service := approval.NewService(approval.Options{
		Computers: computerService,
		Teams:     directory,
		Grants:    grants,
	})
	if err := service.Bootstrap(context.Background()); err != nil {
		t.Fatalf("bootstrap approval service: %v", err)
	}
	return service, directory
}

func TestE2EApprovalLifecycle(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	service, _ := newApprovalService(t, provider, computerService, grants)
	computer := createComputer(t, computerService, memberID, teamID, "lifecycle")

	dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "team", "reason": "team work"},
	})
	if err != nil {
		t.Fatalf("create approval: %v", err)
	}
	if dto.Status != approval.StatusPending || dto.FlowSlug != "computer.share" || dto.FlowVersion != 1 {
		t.Fatalf("unexpected created DTO: %+v", dto)
	}
	if len(dto.CurrentApprovers) != 1 || dto.CurrentApprovers[0] != ownerID {
		t.Fatalf("unexpected approvers: %+v", dto.CurrentApprovers)
	}
	if dto.CreatedAt.IsZero() || dto.Payload["visibility"] != "team" || dto.TargetName != computer.Name {
		t.Fatalf("missing created fields: %+v", dto)
	}
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "team"},
	}); err != approval.ErrAlreadyPending {
		t.Fatalf("duplicate create err=%v want ErrAlreadyPending", err)
	}
	if _, err := service.Get(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID); err != nil {
		t.Fatalf("team owner get: %v", err)
	}
	if _, err := service.Get(context.Background(), approval.Actor{UserID: createUser(t, provider), TeamID: teamID}, dto.ID); err != approval.ErrForbidden {
		t.Fatalf("unrelated get err=%v want forbidden", err)
	}
	approved, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if approved.Status != approval.StatusApproved || len(approved.CurrentApprovers) != 0 || approved.DecidedBy != ownerID || approved.TargetName != computer.Name {
		t.Fatalf("unexpected approved DTO: %+v", approved)
	}
	decision, err := grants.Authorize(context.Background(), grant.AccessRequest{
		Subject: grant.Subject{UserID: memberID, TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: computer.ID}, Permissions: []string{grant.PermissionUse},
	})
	if err != nil || !decision.Allowed {
		t.Fatalf("team grant authorization: %+v err=%v", decision, err)
	}
	updated, err := computerService.Get(context.Background(), computer.ID)
	if err != nil || updated.Visibility != computertypes.VisibilityTeam {
		t.Fatalf("visibility=%v err=%v want team", updated, err)
	}
	if approved.History[len(approved.History)-1].Decision != "approve" {
		t.Fatalf("missing approve history: %+v", approved.History)
	}
}

func TestE2EApprovalSelfOwnedAutoApprove(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	service, _ := newApprovalService(t, provider, computerService, grants)
	computer := createComputer(t, computerService, ownerID, teamID, "auto")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "team"},
	})
	if err != nil {
		t.Fatalf("auto approve create: %v", err)
	}
	if dto.Status != approval.StatusApproved || dto.TargetName != computer.Name {
		t.Fatalf("auto approve status=%s target_name=%q want approved/%q", dto.Status, dto.TargetName, computer.Name)
	}
	if len(dto.History) != 1 || !dto.History[0].Auto || dto.History[0].ActorID != ownerID {
		t.Fatalf("auto history mismatch: %+v", dto.History)
	}
	decision, err := grants.Authorize(context.Background(), grant.AccessRequest{Subject: grant.Subject{TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: computer.ID}, Permissions: []string{grant.PermissionUse}})
	if err != nil || !decision.Allowed {
		t.Fatalf("auto grant authorization: %+v err=%v", decision, err)
	}
}

func TestE2EApprovalRejectCancelExpire(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	service, _ := newApprovalService(t, provider, computerService, grants)
	computer := createComputer(t, computerService, memberID, teamID, "terminal")
	newReq := func() *approval.ApprovalDTO {
		dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{
			TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant",
			Payload: map[string]any{"visibility": "team"},
		})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		return dto
	}
	req := newReq()
	rejected, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, req.ID, approval.DecisionRequest{Decision: "reject", Reason: "not now"})
	if err != nil || rejected.Status != approval.StatusRejected || rejected.DecisionReason != "not now" || rejected.TargetName != computer.Name {
		t.Fatalf("reject: %+v err=%v", rejected, err)
	}
	if decision, _ := grants.Authorize(context.Background(), grant.AccessRequest{Subject: grant.Subject{TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: computer.ID}, Permissions: []string{grant.PermissionUse}}); decision.Allowed {
		t.Fatal("reject must not create grant")
	}
	req = newReq()
	cancelled, err := service.Cancel(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, req.ID, "no longer needed")
	if err != nil || cancelled.Status != approval.StatusCancelled || cancelled.TargetName != computer.Name {
		t.Fatalf("cancel: %+v err=%v", cancelled, err)
	}
	req = newReq()
	n, err := service.ExpireDue(context.Background(), time.Now().UTC().Add(48*time.Hour), 100)
	if err != nil || n < 1 {
		t.Fatalf("expire due n=%d err=%v", n, err)
	}
	expired, err := service.Get(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, req.ID)
	if err != nil || expired.Status != approval.StatusExpired || expired.TargetName != computer.Name {
		t.Fatalf("expire get: %+v err=%v", expired, err)
	}
}

func TestE2EApprovalMembersGrant(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	otherID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	addMember(t, provider, teamID, otherID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	service, _ := newApprovalService(t, provider, computerService, grants)
	computer := createComputer(t, computerService, memberID, teamID, "members")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{
		TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant",
		Payload: map[string]any{"visibility": "members", "member_ids": []string{otherID}},
	})
	if err != nil {
		t.Fatalf("create members approval: %v", err)
	}
	approved, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"})
	if err != nil || approved.Status != approval.StatusApproved {
		t.Fatalf("approve members: %+v err=%v", approved, err)
	}
	decision, err := grants.Authorize(context.Background(), grant.AccessRequest{Subject: grant.Subject{UserID: otherID, TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: computer.ID}, Permissions: []string{grant.PermissionUse}})
	if err != nil || !decision.Allowed {
		t.Fatalf("member grant: %+v err=%v", decision, err)
	}
	notMember, err := grants.Authorize(context.Background(), grant.AccessRequest{Subject: grant.Subject{UserID: createUser(t, provider), TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: computer.ID}, Permissions: []string{grant.PermissionUse}})
	if err != nil || notMember.Allowed {
		t.Fatalf("unexpected member grant: %+v err=%v", notMember, err)
	}
	updated, _ := computerService.Get(context.Background(), computer.ID)
	if updated.Visibility != computertypes.VisibilityMembers {
		t.Fatalf("visibility=%s want members", updated.Visibility)
	}
}

func TestE2EApprovalConcurrentDecision(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	service, _ := newApprovalService(t, provider, computerService, grants)
	computer := createComputer(t, computerService, memberID, teamID, "concurrent")
	dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"})
			errs <- err
		}()
	}
	success, failure := 0, 0
	for i := 0; i < 2; i++ {
		err := <-errs
		if err == nil {
			success++
		} else if err == approval.ErrConflict || err == approval.ErrNotPending || err == approval.ErrFinalizing {
			failure++
		} else {
			t.Fatalf("unexpected concurrent error: %v", err)
		}
	}
	if success != 1 || failure != 1 {
		t.Fatalf("success=%d failure=%d", success, failure)
	}
}

func TestE2EApprovalListVisibility(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	outsiderID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	grants := grant.New()
	service, _ := newApprovalService(t, provider, computerService, grants)
	computer := createComputer(t, computerService, memberID, teamID, "list")
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); err != nil {
		t.Fatalf("create: %v", err)
	}
	page, err := service.List(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.RequestFilter{})
	if err != nil || page.Total < 1 || len(page.Data) < 1 {
		t.Fatalf("requester list: %+v err=%v", page, err)
	}
	ownerPage, err := service.List(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, approval.RequestFilter{})
	if err != nil || ownerPage.Total < 1 {
		t.Fatalf("owner list: %+v err=%v", ownerPage, err)
	}
	outsiderPage, err := service.List(context.Background(), approval.Actor{UserID: outsiderID, TeamID: teamID}, approval.RequestFilter{})
	if err != nil {
		t.Fatalf("outsider list: %v", err)
	}
	for _, item := range outsiderPage.Data {
		if item.ID == page.Data[0].ID {
			t.Fatalf("outsider saw approval: %+v", item)
		}
	}
	if _, err := service.Get(context.Background(), approval.Actor{UserID: outsiderID, TeamID: teamID}, page.Data[0].ID); err != approval.ErrForbidden {
		t.Fatalf("outsider get err=%v want forbidden", err)
	}
}

func TestE2EApprovalLegacyReadable(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	userID := createUser(t, provider)
	service, _ := newApprovalService(t, provider, computer.New().WithTokens(oauth.OAuth), grant.New())
	// A historical row has no flow snapshot. It is readable but not decidable.
	legacy, err := service.Create(context.Background(), approval.Actor{UserID: userID}, approval.CreateRequest{})
	if err == nil || legacy != nil {
		t.Fatalf("invalid create should fail: %+v err=%v", legacy, err)
	}
	page, err := service.List(context.Background(), approval.Actor{UserID: userID}, approval.RequestFilter{})
	if err != nil {
		t.Fatalf("empty list: %v", err)
	}
	if page.Data == nil {
		t.Fatal("page data must be non-nil")
	}
}

func TestE2EApprovalUnsupportedApprover(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	service, _ := newApprovalService(t, provider, computerService, grant.New())
	flowStore := approval.NewModelFlowStore()
	flow := &approval.Flow{
		ID: approval.NewFlowID(), Slug: "computer.share.user", Name: "user approver", Version: 1,
		TargetType: "computer", RequestType: "share", Action: "grant", Scope: "team", TeamID: teamID,
		Steps: []approval.FlowStep{{StepNo: 1, Name: "user", ApproverType: "user", ApproverID: ownerID, Mode: "any", RequiredCount: 1}},
	}
	if err := flowStore.Activate(context.Background(), flow); err != nil {
		t.Fatalf("activate unsupported flow: %v", err)
	}
	computer := createComputer(t, computerService, memberID, teamID, "unsupported")
	if _, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}}); !errors.Is(err, approval.ErrApproverUnsupported) {
		t.Fatalf("unsupported approver err=%v", err)
	}
}

func TestE2EModelsAndDefaultFlow(t *testing.T) {
	_ = testEnvironment(t)
	flowModel := model.Select("__yao.approval_flows")
	if flowModel == nil {
		t.Fatal("approval_flows model is not loaded")
	}
	requestModel := model.Select("__yao.approval_requests")
	if requestModel == nil {
		t.Fatal("approval_requests model is not loaded")
	}
	for _, column := range []string{"flow_id", "flow_slug", "flow_version", "revision", "finalizing_at", "pending_key"} {
		if _, ok := requestModel.Columns[column]; !ok {
			t.Fatalf("approval_requests missing column %s", column)
		}
	}
	grantModel := model.Select("__yao.access_grants")
	if grantModel == nil {
		t.Fatal("access_grants model is not loaded")
	}
	if _, ok := grantModel.Columns["active_key"]; !ok {
		t.Fatal("access_grants missing active_key")
	}
	if _, err := data.Read("yao/models/approval_flows.mod.yao"); err != nil {
		t.Fatalf("approval_flows bindata missing: %v", err)
	}
	store := approval.NewModelFlowStore()
	if err := approval.EnsureDefaultFlows(context.Background(), store); err != nil {
		t.Fatalf("ensure default flows: %v", err)
	}
	if err := approval.EnsureDefaultFlows(context.Background(), store); err != nil {
		t.Fatalf("ensure default flows idempotent: %v", err)
	}
	flow, err := store.ResolveActive(context.Background(), approval.FlowKey{TargetType: "computer", RequestType: "share", Action: "grant"}, "")
	if err != nil || flow == nil || flow.Slug != "computer.share" {
		t.Fatalf("default flow: %+v err=%v", flow, err)
	}
}

func TestE2EApprovalLegacyRequestsReadable(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	userID := createUser(t, provider)
	teamID := createTeam(t, provider, userID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	service, _ := newApprovalService(t, provider, computerService, grant.New())
	legacyID := "apr_legacy_" + uniqueSuffix()
	legacyModel := model.Select("__yao.approval_requests")
	if legacyModel == nil {
		t.Fatal("approval_requests model not loaded")
	}
	columns := []string{"id", "target_type", "target_id", "request_type", "action", "status", "requested_by", "team_id", "current_step", "current_approvers", "history", "payload"}
	values := [][]interface{}{{legacyID, "computer", "cmp_legacy", "share", "grant", "pending", userID, teamID, 1, []string{userID}, []approval.HistoryEntry{}, map[string]any{"visibility": "team"}}}
	if err := legacyModel.Insert(columns, values); err != nil {
		t.Fatalf("insert legacy: %v", err)
	}
	t.Cleanup(func() { _ = legacyModel.Delete(legacyID) })
	dto, err := service.Get(context.Background(), approval.Actor{UserID: userID, TeamID: teamID}, legacyID)
	if err != nil || dto.ID != legacyID || dto.FlowSlug != "" {
		t.Fatalf("legacy get: %+v err=%v", dto, err)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: userID, TeamID: teamID}, legacyID, approval.DecisionRequest{Decision: "approve"}); !errors.Is(err, approval.ErrFlowInvalid) {
		t.Fatalf("legacy decide err=%v", err)
	}
	page, err := service.List(context.Background(), approval.Actor{UserID: userID, TeamID: teamID}, approval.RequestFilter{})
	if err != nil || page.Total < 1 {
		t.Fatalf("legacy list: %+v err=%v", page, err)
	}
}

func TestE2EApprovalEvents(t *testing.T) {
	_ = testEnvironment(t)
	provider := providerOf(t)
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, memberID)
	computerService := computer.New().WithTokens(oauth.OAuth)
	service, _ := newApprovalService(t, provider, computerService, grant.New())
	computer := createComputer(t, computerService, memberID, teamID, "events")

	ch := make(chan *eventtypes.Event, 8)
	subID := event.Subscribe("approval.*", ch)
	defer event.Unsubscribe(subID)

	dto, err := service.Create(context.Background(), approval.Actor{UserID: memberID, TeamID: teamID}, approval.CreateRequest{TargetType: "computer", TargetID: computer.ID, RequestType: "share", Action: "grant", Payload: map[string]any{"visibility": "team"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	requested := waitEvent(t, ch)
	requestedPayload, _ := requested.Payload.(map[string]any)
	if requested.Type != approval.EventTypeRequested || requestedPayload["approval_id"] != dto.ID {
		t.Fatalf("requested event: %+v payload=%v", requested, requested.Payload)
	}
	if _, err := service.Decide(context.Background(), approval.Actor{UserID: ownerID, TeamID: teamID}, dto.ID, approval.DecisionRequest{Decision: "approve"}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	approved := waitEvent(t, ch)
	approvedPayload, _ := approved.Payload.(map[string]any)
	if approved.Type != approval.EventTypeApproved || approvedPayload["status"] != approval.StatusApproved {
		t.Fatalf("approved event: %+v payload=%v", approved, approved.Payload)
	}
}

func waitEvent(t *testing.T, ch <-chan *eventtypes.Event) *eventtypes.Event {
	t.Helper()
	select {
	case ev := <-ch:
		if ev == nil {
			t.Fatal("nil event")
		}
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for approval event")
		return nil
	}
}
