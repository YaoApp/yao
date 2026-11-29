//go:build e2e

package approvals_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/e2e/client"
	"github.com/yaoapp/yao/e2e/env"
	"github.com/yaoapp/yao/modules/approval"
	"github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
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
	if approved.Status != approval.StatusApproved || approved.DecidedBy != ownerID {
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

	rejectComputer := createComputer(t, computerSvc, memberID, teamID)
	resp, body, err = memberClient.PostJSON("/v1/approvals", map[string]any{
		"target_type": "computer", "target_id": rejectComputer.ID, "request_type": "share", "action": "grant",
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
	if rejected.Status != approval.StatusRejected || rejected.DecisionReason != "no" {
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
