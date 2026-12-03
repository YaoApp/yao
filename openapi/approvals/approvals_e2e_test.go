//go:build e2e

package approvals_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/e2e/client"
	"github.com/yaoapp/yao/e2e/env"
	"github.com/yaoapp/yao/modules/approval"
	"github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	commontypes "github.com/yaoapp/yao/modules/types"
	"github.com/yaoapp/yao/openapi"
	"github.com/yaoapp/yao/openapi/oauth"
	oauthtypes "github.com/yaoapp/yao/openapi/oauth/types"
	userpkg "github.com/yaoapp/yao/openapi/user"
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

func TestE2EApprovalHTTP(t *testing.T) {
	environment := testEnvironment(t)
	provider, err := oauthService().GetUserProvider()
	if err != nil {
		t.Fatalf("get user provider: %v", err)
	}
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, ownerID, "team:owner")
	addMember(t, provider, teamID, memberID, "team:member")
	computerSvc := computer.New().WithTokens(oauth.OAuth)
	computer := createComputer(t, computerSvc, memberID, teamID)

	memberToken := loginToken(t, memberID, teamID)
	ownerToken := loginToken(t, ownerID, teamID)
	ownerNoDecide := loginTokenWithScopes(t, ownerID, teamID, []string{"approval:approvals:write:own", "approval:approvals:read:own"})
	noDecideClient := client.New(environment.BaseURL)
	noDecideClient.Token = ownerNoDecide
	memberClient := client.New(environment.BaseURL)
	memberClient.Token = memberToken
	ownerClient := client.New(environment.BaseURL)
	ownerClient.Token = ownerToken

	anon := client.New(environment.BaseURL)
	resp, body, err := anon.PostJSON("/v1/approvals", map[string]any{"target_type": "computer"})
	if err != nil {
		t.Fatalf("anonymous create: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous status=%d body=%s", resp.StatusCode, body)
	}

	reqBody := map[string]any{
		"target_type": "computer", "target_id": computer.ID, "request_type": "share", "action": "grant",
		"payload": map[string]any{"visibility": "team", "reason": "e2e"},
	}
	resp, body, err = memberClient.PostJSON("/v1/approvals", reqBody)
	if err != nil {
		t.Fatalf("create approval: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", resp.StatusCode, body)
	}
	var created approval.ApprovalDTO
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode created: %v body=%s", err, body)
	}
	if created.ID == "" || created.Status != approval.StatusPending || created.FlowSlug != "computer.share" {
		t.Fatalf("unexpected created: %+v", created)
	}
	if created.TargetName != computer.Name {
		t.Fatalf("created target_name=%q want %q", created.TargetName, computer.Name)
	}

	resp, body, err = memberClient.Get("/v1/approvals?page=1&page_size=20")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("member list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var page struct {
		Data     []approval.ApprovalDTO `json:"data"`
		Total    int                    `json:"total"`
		Page     int                    `json:"page"`
		PageSize int                    `json:"page_size"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("decode page: %v body=%s", err, body)
	}
	if page.Total < 1 || page.Page != 1 || page.PageSize != 20 {
		t.Fatalf("unexpected page: %+v", page)
	}

	resp, body, err = memberClient.Get("/v1/approvals/" + created.ID)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("member get status=%v body=%s err=%v", resp.StatusCode, body, err)
	}

	resp, body, err = ownerClient.Get("/v1/approvals?status=pending")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner pending list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var ownerPage struct {
		Data []approval.ApprovalDTO `json:"data"`
	}
	if err := json.Unmarshal(body, &ownerPage); err != nil {
		t.Fatalf("decode owner page: %v body=%s", err, body)
	}
	foundTarget := false
	for _, entry := range ownerPage.Data {
		if entry.ID == created.ID {
			foundTarget = true
			if entry.TargetName != computer.Name {
				t.Fatalf("owner list target_name=%q want %q", entry.TargetName, computer.Name)
			}
		}
	}
	if !foundTarget {
		t.Fatalf("owner pending list missing created approval: %s", body)
	}

	resp, body, err = ownerClient.Get("/v1/approvals/" + created.ID)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner get status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var ownerDetail approval.ApprovalDTO
	if err := json.Unmarshal(body, &ownerDetail); err != nil {
		t.Fatalf("decode owner detail: %v body=%s", err, body)
	}
	if ownerDetail.TargetName != computer.Name {
		t.Fatalf("owner detail target_name=%q want %q", ownerDetail.TargetName, computer.Name)
	}

	resp, body, err = ownerClient.Get("/v1/computers/" + computer.ID)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("team owner direct computer read status=%v body=%s err=%v", resp.StatusCode, body, err)
	}

	resp, body, err = noDecideClient.PostJSON("/v1/approvals/"+created.ID+"/approve", map[string]any{"reason": ""})
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("scope denial status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	resp, body, err = ownerClient.PostJSON("/v1/approvals/"+created.ID+"/approve", map[string]any{"reason": ""})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner approve status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var approved approval.ApprovalDTO
	if err := json.Unmarshal(body, &approved); err != nil {
		t.Fatalf("decode approved: %v body=%s", err, body)
	}
	if approved.Status != approval.StatusApproved || approved.DecidedBy != ownerID || approved.TargetName != computer.Name {
		t.Fatalf("unexpected approved: %+v", approved)
	}

	decision, err := grant.New().Authorize(context.Background(), grant.AccessRequest{
		Subject:     grant.Subject{UserID: memberID, TeamID: teamID},
		Resource:    grant.Resource{Type: grant.ResourceComputer, ID: computer.ID},
		Permissions: []string{grant.PermissionUse},
	})
	if err != nil || !decision.Allowed {
		t.Fatalf("grant authorization: %+v err=%v", decision, err)
	}
	updated, err := computerSvc.Get(context.Background(), computer.ID)
	if err != nil || updated.Visibility != computertypes.VisibilityTeam {
		t.Fatalf("visibility=%v err=%v", updated, err)
	}

	resp, body, err = memberClient.PostJSON("/v1/approvals/"+created.ID+"/approve", map[string]any{"reason": ""})
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member approve status=%v body=%s err=%v", resp.StatusCode, body, err)
	}

	resp, body, err = memberClient.PostJSON("/v1/approvals", map[string]any{
		"target_type": "computer", "target_id": computer.ID, "request_type": "share", "action": "grant",
		"payload": map[string]any{"visibility": "team"},
	})
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create reject approval status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var rejectCreated approval.ApprovalDTO
	if err := json.Unmarshal(body, &rejectCreated); err != nil {
		t.Fatalf("decode reject created: %v body=%s", err, body)
	}
	resp, body, err = ownerClient.PostJSON("/v1/approvals/"+rejectCreated.ID+"/reject", map[string]any{"reason": "no"})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner reject status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var rejected approval.ApprovalDTO
	if err := json.Unmarshal(body, &rejected); err != nil {
		t.Fatalf("decode rejected: %v body=%s", err, body)
	}
	if rejected.Status != approval.StatusRejected || rejected.DecisionReason != "no" || rejected.TargetName != computer.Name {
		t.Fatalf("unexpected rejected: %+v", rejected)
	}
}

func oauthService() *oauth.Service {
	return openapi.Server.OAuth.(*oauth.Service)
}

func createUser(t *testing.T, provider oauthtypes.UserProvider) string {
	t.Helper()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	data := maps.MapStrAny{
		"preferred_username": "http_" + suffix,
		"email":              "http_" + suffix + "@example.com",
		"password":           "TestPass123!",
		"name":               "HTTP User " + suffix,
		"status":             "active",
		"role_id":            "user:free",
		"type_id":            "free",
		"email_verified":     true,
	}
	if _, err := provider.CreateUser(context.Background(), data); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return data["user_id"].(string)
}

func createTeam(t *testing.T, provider oauthtypes.UserProvider, ownerID string) string {
	t.Helper()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	data := maps.MapStrAny{
		"name": "HTTP Team " + suffix, "display_name": "HTTP Team " + suffix,
		"owner_id": ownerID, "status": "active", "type": "corporation", "type_id": "free", "role_id": "team:owner",
	}
	if _, err := provider.CreateTeam(context.Background(), data); err != nil {
		t.Fatalf("create team: %v", err)
	}
	return data["team_id"].(string)
}

func addMember(t *testing.T, provider oauthtypes.UserProvider, teamID, userID, roleID string) {
	t.Helper()
	data := maps.MapStrAny{"team_id": teamID, "user_id": userID, "role_id": roleID, "member_type": "user", "status": "active"}
	if _, err := provider.CreateMember(context.Background(), data); err != nil {
		t.Fatalf("create member: %v", err)
	}
}

func createComputer(t *testing.T, service *computer.Service, ownerID, teamID string) *computertypes.Computer {
	t.Helper()
	item, err := service.Create(context.Background(), computertypes.CreateComputerRequest{
		NodeID: "node-http-" + fmt.Sprintf("%d", time.Now().UnixNano()), Name: "HTTP computer",
		ProviderType: "local", Scope: computertypes.ScopeTeam, Visibility: computertypes.VisibilityPrivate,
		Status: computertypes.StatusOffline, UserID: ownerID, TeamID: teamID,
	})
	if err != nil {
		t.Fatalf("create computer: %v", err)
	}
	return item
}

func loginToken(t *testing.T, userID, teamID string) string {
	t.Helper()
	return loginTokenWithScopes(t, userID, teamID, []string{"approval:approvals:write:own", "approval:approvals:read:own", "approval:approvals:decide:own", "approval:approvals:read:all", "approval:approvals:manage"})
}

func loginTokenWithScopes(t *testing.T, userID, teamID string, scopes []string) string {
	t.Helper()
	login, err := userpkg.LoginByTeamID(userID, teamID, &oauthtypes.LoginContext{Scopes: scopes})
	if err != nil {
		t.Fatalf("login %s: %v", userID, err)
	}
	if login.AccessToken == "" {
		t.Fatalf("empty token for %s", userID)
	}
	return login.AccessToken
}

func TestE2ETeamMemberCanConnectOwnComputer(t *testing.T) {
	environment := testEnvironment(t)
	provider, err := oauthService().GetUserProvider()
	if err != nil {
		t.Fatalf("get user provider: %v", err)
	}
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, ownerID, "team:owner")
	addMember(t, provider, teamID, memberID, "team:member")

	memberClient := client.New(environment.BaseURL)
	memberClient.Token = loginTokenWithScopes(t, memberID, teamID, []string{
		"computer:computers:write:own",
		"computer:computers:read:own",
		"approval:approvals:write:own",
		"approval:approvals:read:own",
	})
	resp, body, err := memberClient.PostJSON("/v1/computers/connect", map[string]any{
		"name": "Member own computer", "visibility": "private",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("team member connect status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var connected struct {
		ComputerID string `json:"computer_id"`
	}
	if err := json.Unmarshal(body, &connected); err != nil || connected.ComputerID == "" {
		t.Fatalf("decode connect response=%s err=%v", body, err)
	}
	computerSvc := computer.New().WithTokens(oauth.OAuth)
	item, err := computerSvc.Get(context.Background(), connected.ComputerID)
	if err != nil || item.UserID != memberID || item.TeamID != teamID {
		t.Fatalf("connected computer owner=%+v err=%v", item, err)
	}

	resp, body, err = memberClient.Get("/v1/computers?page=1&page_size=100")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("member own list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var memberList struct {
		Data []computertypes.Computer `json:"data"`
	}
	if err := json.Unmarshal(body, &memberList); err != nil {
		t.Fatalf("decode member list: %v body=%s", err, body)
	}
	memberOwn := false
	for _, entry := range memberList.Data {
		if entry.ID == item.ID {
			memberOwn = true
		}
	}
	if !memberOwn {
		t.Fatalf("member cannot see own Computer: %s", body)
	}

	thirdID := createUser(t, provider)
	addMember(t, provider, teamID, thirdID, "team:member")
	thirdClient := client.New(environment.BaseURL)
	thirdClient.Token = loginTokenWithScopes(t, thirdID, teamID, []string{"computer:computers:read:own"})
	resp, body, err = thirdClient.Get("/v1/computers?page=1&page_size=100")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("unauthorized member list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var thirdList struct {
		Data []computertypes.Computer `json:"data"`
	}
	if err := json.Unmarshal(body, &thirdList); err != nil {
		t.Fatalf("decode unauthorized member list: %v body=%s", err, body)
	}
	for _, entry := range thirdList.Data {
		if entry.ID == item.ID {
			t.Fatalf("unauthorized member saw Computer before grant: %+v", entry)
		}
	}

	resp, body, err = memberClient.PostJSON("/v1/approvals", map[string]any{
		"target_type": "computer", "target_id": item.ID, "request_type": "share", "action": "grant",
		"payload": map[string]any{"visibility": "team"},
	})
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("member create approval status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var approvalDTO approval.ApprovalDTO
	if err := json.Unmarshal(body, &approvalDTO); err != nil || approvalDTO.TargetName != item.Name {
		t.Fatalf("unexpected approval response=%s err=%v", body, err)
	}

	ownerClient := client.New(environment.BaseURL)
	ownerClient.Token = loginTokenWithScopes(t, ownerID, teamID, []string{
		"approval:approvals:write:own", "approval:approvals:read:own", "approval:approvals:decide:own",
		"computer:computers:read:team", "computer:computers:read:own",
	})
	resp, body, err = ownerClient.Get("/v1/approvals?status=pending")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner pending list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var ownerApprovals struct {
		Data []approval.ApprovalDTO `json:"data"`
	}
	if err := json.Unmarshal(body, &ownerApprovals); err != nil {
		t.Fatalf("decode owner approvals: %v body=%s", err, body)
	}
	foundApproval := false
	for _, entry := range ownerApprovals.Data {
		if entry.ID == approvalDTO.ID {
			foundApproval = true
		}
	}
	if !foundApproval {
		t.Fatalf("owner could not see member approval: %s", body)
	}

	// R-29: visibility alone does not expose the Computer. The Team Owner can
	// only see it after the approval writes team/use access_grants.
	resp, body, err = ownerClient.Get("/v1/computers?page=1&page_size=100")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner pre-grant list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var preGrantList struct {
		Data []computertypes.Computer `json:"data"`
	}
	if err := json.Unmarshal(body, &preGrantList); err != nil {
		t.Fatalf("decode pre-grant list: %v body=%s", err, body)
	}
	for _, entry := range preGrantList.Data {
		if entry.ID == item.ID {
			t.Fatalf("visibility leaked Computer before grant: %+v", entry)
		}
	}
	resp, body, err = ownerClient.Get("/v1/computers/" + item.ID)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("owner pre-grant detail status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	resp, body, err = ownerClient.Get("/v1/computers/" + item.ID + "/status")
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("owner pre-grant status status=%v body=%s err=%v", resp.StatusCode, body, err)
	}

	resp, body, err = ownerClient.PostJSON("/v1/approvals/"+approvalDTO.ID+"/approve", map[string]any{"reason": ""})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner approve status=%v body=%s err=%v", resp.StatusCode, body, err)
	}

	resp, body, err = ownerClient.Get("/v1/computers?page=1&page_size=100")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner post-grant list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var postGrantList struct {
		Data []computertypes.Computer `json:"data"`
	}
	if err := json.Unmarshal(body, &postGrantList); err != nil {
		t.Fatalf("decode post-grant list: %v body=%s", err, body)
	}
	foundComputer := false
	for _, entry := range postGrantList.Data {
		if entry.ID == item.ID {
			foundComputer = true
		}
	}
	if !foundComputer {
		t.Fatalf("approved Computer missing from owner list: %s", body)
	}
	resp, body, err = ownerClient.Get("/v1/computers/" + item.ID)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner post-grant detail status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	resp, body, err = ownerClient.Get("/v1/computers/" + item.ID + "/status")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner post-grant status status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var ownerStatus struct {
		ComputerID string `json:"computer_id"`
		Status     string `json:"status"`
	}
	if err := json.Unmarshal(body, &ownerStatus); err != nil || ownerStatus.ComputerID != item.ID || ownerStatus.Status == "" {
		t.Fatalf("unexpected owner status: %+v err=%v body=%s", ownerStatus, err, body)
	}

	otherTeamOwner := createUser(t, provider)
	otherTeamID := createTeam(t, provider, otherTeamOwner)
	addMember(t, provider, otherTeamID, otherTeamOwner, "team:owner")
	otherTeamViewer := createUser(t, provider)
	addMember(t, provider, otherTeamID, otherTeamViewer, "team:member")
	otherTeamClient := client.New(environment.BaseURL)
	otherTeamClient.Token = loginTokenWithScopes(t, otherTeamViewer, otherTeamID, []string{"computer:computers:read:team", "computer:computers:read:own"})
	resp, body, err = otherTeamClient.Get("/v1/computers?page=1&page_size=100")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("other team list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var otherTeamList struct {
		Data []computertypes.Computer `json:"data"`
	}
	if err := json.Unmarshal(body, &otherTeamList); err != nil {
		t.Fatalf("decode other team list: %v body=%s", err, body)
	}
	for _, entry := range otherTeamList.Data {
		if entry.ID == item.ID {
			t.Fatalf("other team saw shared Computer: %+v", entry)
		}
	}
	resp, body, err = otherTeamClient.Get("/v1/computers/" + item.ID)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other team detail status=%v body=%s err=%v", resp.StatusCode, body, err)
	}

	// Revoking the team grant must remove both list and detail visibility.
	grants := grant.New()
	grantPage, err := grants.List(context.Background(), grant.Filter{ResourceType: grant.ResourceComputer, ResourceID: item.ID, SubjectType: grant.SubjectTeam, SubjectID: teamID, Status: grant.StatusActive, Pagination: commontypes.Pagination{Page: 1, PageSize: 10}})
	if err != nil || grantPage.Total == 0 {
		t.Fatalf("find active team grant: %+v err=%v", grantPage, err)
	}
	if _, err := grants.Revoke(context.Background(), grantPage.Data[0].ID, ownerID, "e2e revoke"); err != nil {
		t.Fatalf("revoke team grant: %v", err)
	}
	resp, body, err = ownerClient.Get("/v1/computers/" + item.ID)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("owner revoked detail status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	resp, body, err = ownerClient.Get("/v1/computers/" + item.ID + "/status")
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("owner revoked status status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	resp, body, err = ownerClient.Get("/v1/computers?page=1&page_size=100")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("owner revoked list status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	if err := json.Unmarshal(body, &postGrantList); err != nil {
		t.Fatalf("decode revoked list: %v body=%s", err, body)
	}
	for _, entry := range postGrantList.Data {
		if entry.ID == item.ID {
			t.Fatalf("revoked Computer still visible: %+v", entry)
		}
	}

	// The member can manage their own computer but must not be able to edit
	// another computer in the same team.
	other, err := computerSvc.Create(context.Background(), computertypes.CreateComputerRequest{
		NodeID: "node-r29-owner-" + fmt.Sprint(time.Now().UnixNano()), Name: "Owner computer",
		ProviderType: "local", Scope: computertypes.ScopeTeam, Visibility: computertypes.VisibilityPrivate,
		Status: computertypes.StatusOffline, UserID: ownerID, TeamID: teamID,
	})
	if err != nil {
		t.Fatalf("create owner computer: %v", err)
	}
	req, err := http.NewRequest(http.MethodPatch, environment.BaseURL+"/v1/computers/"+other.ID, strings.NewReader(`{"name":"stolen"}`))
	if err != nil {
		t.Fatalf("build patch request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, body, err = memberClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member edit other computer status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
}

func TestE2ETeamMemberDeleteOwnComputerScope(t *testing.T) {
	environment := testEnvironment(t)
	provider, err := oauthService().GetUserProvider()
	if err != nil {
		t.Fatalf("get user provider: %v", err)
	}
	ownerID := createUser(t, provider)
	memberID := createUser(t, provider)
	teamID := createTeam(t, provider, ownerID)
	addMember(t, provider, teamID, ownerID, "team:owner")
	addMember(t, provider, teamID, memberID, "team:member")

	// nil Scopes means the token is issued from the role scopes loaded by the
	// app config. This is the path that exposed the missing team:member scope.
	memberToken := loginTokenWithScopes(t, memberID, teamID, nil)
	memberClient := client.New(environment.BaseURL)
	memberClient.Token = memberToken
	resp, body, err := memberClient.PostJSON("/v1/computers/connect", map[string]any{
		"name": "Member delete computer", "visibility": "private",
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("member connect status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	var connected struct {
		ComputerID string `json:"computer_id"`
		NodeToken  string `json:"node_token"`
	}
	if err := json.Unmarshal(body, &connected); err != nil || connected.ComputerID == "" {
		t.Fatalf("decode connect: %s err=%v", body, err)
	}

	teamOwnerToken := loginTokenWithScopes(t, ownerID, teamID, []string{
		"computer:computers:delete:own",
		"computer:computers:read:team",
	})
	teamOwnerClient := client.New(environment.BaseURL)
	teamOwnerClient.Token = teamOwnerToken
	resp, body, err = teamOwnerClient.Do(newRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+connected.ComputerID, ""))
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("team owner delete non-owned status=%v body=%s err=%v", resp.StatusCode, body, err)
	}

	resp, body, err = memberClient.Do(newRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+connected.ComputerID, ""))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("member delete own status=%v body=%s err=%v", resp.StatusCode, body, err)
	}
	if _, err := oauth.OAuth.ValidateNodeToken(context.Background(), connected.NodeToken); err == nil {
		t.Fatal("node token remained valid after member delete")
	}
	svc := computer.New().WithTokens(oauth.OAuth)
	if _, err := svc.Get(context.Background(), connected.ComputerID); err == nil {
		t.Fatal("computer remained after member delete")
	}
}

func newRequest(method, url, body string) *http.Request {
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestE2EApprovalHTTPWorkspace(t *testing.T) {
	environment := testEnvironment(t)
	provider, err := oauthService().GetUserProvider()
	if err != nil {
		t.Fatal(err)
	}
	teamOwner := createUser(t, provider)
	workspaceOwner := createUser(t, provider)
	editorID := createUser(t, provider)
	teamID := createTeam(t, provider, teamOwner)
	addMember(t, provider, teamID, teamOwner, "team:owner")
	addMember(t, provider, teamID, workspaceOwner, "team:member")
	addMember(t, provider, teamID, editorID, "team:member")
	computerService := computer.New().WithTokens(oauth.OAuth)
	computer := createComputer(t, computerService, workspaceOwner, teamID)
	workspaceID := "ws_r43_http_" + fmt.Sprintf("%d", time.Now().UnixNano())
	mod := model.Select("__yao.workspaces")
	if mod == nil {
		t.Fatal("workspaces model unavailable")
	}
	if err := mod.Insert(
		[]string{"id", "name", "description", "scope", "visibility", "computer_id", "remote_id", "status", "position", "pinned", "listed", "metadata", "__yao_created_by", "__yao_team_id"},
		[][]interface{}{{workspaceID, "R43 HTTP Workspace", "", "team", "private", computer.ID, "", "active", 0, false, true, map[string]any{}, workspaceOwner, teamID}},
	); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mod.Delete(workspaceID) })

	ownerToken := loginToken(t, workspaceOwner, teamID)
	teamOwnerToken := loginToken(t, teamOwner, teamID)
	ownerClient := client.New(environment.BaseURL)
	ownerClient.Token = ownerToken
	teamOwnerClient := client.New(environment.BaseURL)
	teamOwnerClient.Token = teamOwnerToken

	resp, body, err := ownerClient.PostJSON("/v1/approvals", map[string]any{
		"target_type": "workspace", "target_id": workspaceID, "request_type": "share", "action": "grant",
		"payload": map[string]any{
			"visibility": "members",
			"members":    []map[string]any{{"subject_type": "user", "subject_id": editorID, "role": "editor"}},
		},
	})
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create workspace approval status=%v err=%v body=%s", resp, err, body)
	}
	var created approval.ApprovalDTO
	if err := json.Unmarshal(body, &created); err != nil || created.TargetName != "R43 HTTP Workspace" || created.FlowSlug != "workspace.share" {
		t.Fatalf("created=%+v err=%v body=%s", created, err, body)
	}
	resp, body, err = teamOwnerClient.PostJSON("/v1/approvals/"+created.ID+"/approve", map[string]any{"reason": "ok"})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("approve status=%v err=%v body=%s", resp, err, body)
	}
	row, err := mod.Find(workspaceID, model.QueryParam{})
	if err != nil || fmt.Sprint(row["visibility"]) != "shared" {
		t.Fatalf("workspace visibility row=%v err=%v", row, err)
	}
	decision, err := grant.New().Authorize(context.Background(), grant.AccessRequest{
		Subject: grant.Subject{UserID: editorID, TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceWorkspace, ID: workspaceID},
		Permissions: []string{"read", "write"},
	})
	if err != nil || !decision.Allowed {
		t.Fatalf("workspace grant=%+v err=%v", decision, err)
	}
}
