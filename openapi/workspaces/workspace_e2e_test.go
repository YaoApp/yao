//go:build e2e

package workspaces_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/e2e/client"
	"github.com/yaoapp/yao/e2e/env"
	computer "github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	"github.com/yaoapp/yao/openapi"
	"github.com/yaoapp/yao/openapi/oauth"
	userpkg "github.com/yaoapp/yao/openapi/user"
	taipkg "github.com/yaoapp/yao/tai"
)

var sharedEnv *env.Environment
var sharedErr error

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

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func TestE2EWorkspaceHTTPLifecycle(t *testing.T) {
	environment := testEnvironment(t)
	service, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || service == nil {
		t.Fatalf("unexpected OAuth service %T", openapi.Server.OAuth)
	}
	ctx := context.Background()
	provider, err := service.GetUserProvider()
	if err != nil {
		t.Fatal(err)
	}
	admin, err := provider.GetUserByEmail(ctx, "admin@e2e.local")
	if err != nil {
		t.Fatal(err)
	}
	userID := fmt.Sprint(admin["user_id"])
	login, err := userpkg.LoginByUserID(userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	computers := computer.New().WithTokens(service)
	connected, err := computers.Connect(ctx, computertypes.ConnectRequest{
		Name: "Workspace HTTP E2E Computer", Visibility: computertypes.VisibilityPrivate,
		Scope: computertypes.ScopeUser, UserID: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = computers.Delete(context.Background(), connected.ComputerID) })

	server, err := taipkg.NewServer(taipkg.Config{
		TransportPort: freePort(t), OAuth: service,
		Observer: &taipkg.ComputerObserver{Computers: computers},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	dataDir := t.TempDir()
	cmd := exec.Command(environment.TaiBin, "start",
		"--node-id", connected.NodeID, "--node-token", connected.NodeToken,
		"--server", environment.BaseURL, "--data", dataDir,
		"--log-level", "debug", "--log-file", filepath.Join(dataDir, "tai.log"),
	)
	cmd.Env = append(os.Environ(), "TAI_HOME="+filepath.Join(dataDir, "home"))
	cmd.Dir = dataDir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	deadline := time.Now().Add(20 * time.Second)
	for {
		item, err := computers.Get(ctx, connected.ComputerID)
		if err == nil && item != nil && item.Status == computertypes.StatusOnline {
			break
		}
		if time.Now().After(deadline) {
			if data, err := os.ReadFile(filepath.Join(dataDir, "tai.log")); err == nil {
				lines := strings.Split(string(data), "\n")
				if len(lines) > 40 {
					lines = lines[len(lines)-40:]
				}
				t.Logf("tai log:\n%s", strings.Join(lines, "\n"))
			}
			t.Fatalf("Tai node did not register: %+v", item)
		}
		time.Sleep(100 * time.Millisecond)
	}

	httpClient := client.New(environment.BaseURL)
	httpClient.Token = login.AccessToken
	resp, body, err := httpClient.PostJSON("/v1/workspaces", map[string]any{
		"name": "HTTP Workspace", "computer_id": connected.ComputerID,
	})
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create workspace status=%v err=%v body=%s", resp, err, body)
	}
	if strings.Contains(string(body), "_provisioning_state") || strings.Contains(string(body), "_request_hash") {
		t.Fatalf("internal metadata leaked: %s", body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.ID == "" {
		t.Fatalf("workspace body=%s err=%v", body, err)
	}
	var createFields map[string]any
	if err := json.Unmarshal(body, &createFields); err != nil {
		t.Fatal(err)
	}
	if createFields["owner"] != userID || createFields["current_user_role"] != "owner" {
		t.Fatalf("workspace identity fields=%s", body)
	}
	permissions, _ := createFields["permissions"].([]any)
	hasShare := false
	for _, permission := range permissions {
		if permission == "share" {
			hasShare = true
		}
	}
	if !hasShare {
		t.Fatalf("owner permissions missing share: %s", body)
	}
	t.Cleanup(func() {
		_, _, _ = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/workspaces/"+created.ID, ""))
	})
	workspaceModel := model.Select("__yao.workspaces")
	if workspaceModel == nil {
		t.Fatal("workspaces model not loaded")
	}
	if err := workspaceModel.Update(created.ID, maps.MapStrAny{"__i18n": map[string]interface{}{
		"zh-CN": map[string]interface{}{"name": "研究笔记", "description": "描述"},
	}}); err != nil {
		t.Fatal(err)
	}
	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID)
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"__i18n"`) || !strings.Contains(string(body), "研究笔记") {
		t.Fatalf("i18n status=%v err=%v body=%s", resp, err, body)
	}

	resp, body, err = httpClient.Get("/v1/workspaces?computer_id=" + url.QueryEscape(connected.ComputerID))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("list status=%v err=%v body=%s", resp, err, body)
	}
	var page struct {
		Data  []map[string]any `json:"data"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(body, &page); err != nil || page.Total != 1 || len(page.Data) != 1 {
		t.Fatalf("page=%+v body=%s", page, body)
	}

	fileURL := environment.BaseURL + "/v1/workspaces/" + created.ID + "/files/content?branch=main&path=" + url.QueryEscape("hello.txt")
	req, _ := http.NewRequest(http.MethodPut, fileURL, strings.NewReader("workspace http"))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+login.AccessToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("write status=%v err=%v", resp, err)
	}
	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID + "/files/content?branch=main&path=" + url.QueryEscape("hello.txt"))
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "workspace http" {
		t.Fatalf("read status=%v err=%v body=%s", resp, err, body)
	}

	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID + "/members")
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"source":"owner"`) || !strings.Contains(string(body), `"role":"owner"`) {
		t.Fatalf("members status=%v err=%v body=%s", resp, err, body)
	}

	// Add a non-owner user and a team grant, then verify member visibility and share denial.
	second, err := provider.GetUserByEmail(ctx, "user@e2e.local")
	if err != nil {
		t.Fatal(err)
	}
	secondID := fmt.Sprint(second["user_id"])
	grants := grant.New()
	if _, err := grants.EnsureActive(ctx, grant.GrantInput{
		ResourceType: grant.ResourceWorkspace, ResourceID: created.ID,
		SubjectType: grant.SubjectUser, SubjectID: secondID,
		Permissions: []string{"read", "use"}, GrantedBy: userID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := grants.EnsureActive(ctx, grant.GrantInput{
		ResourceType: grant.ResourceComputer, ResourceID: connected.ComputerID,
		SubjectType: grant.SubjectUser, SubjectID: secondID,
		Permissions: []string{grant.PermissionUse}, GrantedBy: userID,
	}); err != nil {
		t.Fatal(err)
	}
	teamID := "team_r41_members"
	if _, err := grants.EnsureActive(ctx, grant.GrantInput{
		ResourceType: grant.ResourceWorkspace, ResourceID: created.ID,
		SubjectType: grant.SubjectTeam, SubjectID: teamID,
		Permissions: []string{"read"}, GrantedBy: userID,
	}); err != nil {
		t.Fatal(err)
	}
	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID + "/members")
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"subject_type":"team"`) {
		t.Fatalf("team members status=%v err=%v body=%s", resp, err, body)
	}
	secondLogin, err := userpkg.LoginByUserID(secondID, nil)
	if err != nil {
		t.Fatal(err)
	}
	secondClient := client.New(environment.BaseURL)
	secondClient.Token = secondLogin.AccessToken
	resp, body, err = secondClient.Get("/v1/workspaces/" + created.ID)
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"current_user_role":"viewer"`) {
		t.Fatalf("second get status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = secondClient.Get("/v1/workspaces/" + created.ID + "/members")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("second members status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = secondClient.PostJSON("/v1/workspaces/"+created.ID+"/files/share?branch=main", map[string]any{"path": "hello.txt", "expires_in_days": 7})
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer share status=%v err=%v body=%s", resp, err, body)
	}

	resp, body, err = httpClient.PostJSON("/v1/workspaces/"+created.ID+"/files/share?branch=main", map[string]any{
		"path": "hello.txt", "expires_in_days": 2,
	})
	if err != nil || resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid share expiry status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = httpClient.PostJSON("/v1/workspaces/"+created.ID+"/files/mkdir?branch=main", map[string]any{"path": "share-dir"})
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("mkdir for share status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = httpClient.PostJSON("/v1/workspaces/"+created.ID+"/files/share?branch=main", map[string]any{
		"path": "share-dir", "expires_in_days": 7,
	})
	if err != nil || resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("directory share status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = httpClient.PostJSON("/v1/workspaces/"+created.ID+"/files/share?branch=main", map[string]any{
		"path": "hello.txt", "expires_in_days": 7,
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("share create status=%v err=%v body=%s", resp, err, body)
	}
	var shared struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &shared); err != nil || shared.ID == "" || shared.URL == "" {
		t.Fatalf("share body=%s err=%v", body, err)
	}
	resp, err = http.Get(shared.URL)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("share public status=%v err=%v", resp, err)
	}
	var publicBody []byte
	if resp.Body != nil {
		publicBody, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	if string(publicBody) != "workspace http" {
		t.Fatalf("share public body=%s", publicBody)
	}
	// The share is a copy; changing the source must not change the link.
	changeReq, _ := http.NewRequest(http.MethodPut, fileURL, strings.NewReader("changed source"))
	changeReq.Header.Set("Content-Type", "application/octet-stream")
	changeReq.Header.Set("Authorization", "Bearer "+login.AccessToken)
	resp, err = http.DefaultClient.Do(changeReq)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("change source status=%v err=%v", resp, err)
	}
	resp, err = http.Get(shared.URL)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("share copy status=%v err=%v", resp, err)
	}
	copyBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(copyBody) != "workspace http" {
		t.Fatalf("share copy body=%s", copyBody)
	}
	parts := strings.Split(strings.TrimRight(shared.URL, "/"), "/")
	token := parts[len(parts)-2]
	loginOtpReq, _ := http.NewRequest(http.MethodPost, environment.BaseURL+"/v1/otp/login", strings.NewReader(fmt.Sprintf(`{"code":%q}`, token)))
	loginOtpReq.Header.Set("Content-Type", "application/json")
	otpResp, err := http.DefaultClient.Do(loginOtpReq)
	if err != nil || otpResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("share OTP login status=%v err=%v", otpResp, err)
	}
	resp, body, err = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/shares/"+shared.ID, ""))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("share revoke status=%v err=%v body=%s", resp, err, body)
	}
	resp, err = http.Get(shared.URL)
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("share revoked status=%v err=%v", resp, err)
	}

	genericBody := fmt.Sprintf(`{"resource_type":"workspace_file","resource_id":%q,"resource_ref":"main:hello.txt","expires_in_days":7}`, created.ID)
	genericReq, _ := http.NewRequest(http.MethodPost, environment.BaseURL+"/v1/shares", strings.NewReader(genericBody))
	genericReq.Header.Set("Content-Type", "application/json")
	genericReq.Header.Set("Authorization", "Bearer "+login.AccessToken)
	genericReq.Header.Set("Idempotency-Key", "r41-generic-share")
	resp, err = http.DefaultClient.Do(genericReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("generic share status=%v err=%v", resp, err)
	}
	var genericShared struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	genericBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err := json.Unmarshal(genericBytes, &genericShared); err != nil || genericShared.URL == "" {
		t.Fatalf("generic share body=%s err=%v", genericBytes, err)
	}
	resp, err = http.Get(genericShared.URL)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("generic share public status=%v err=%v", resp, err)
	}
	if resp.Body != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	// Same key and same request must replay the same share.
	replayReq, _ := http.NewRequest(http.MethodPost, environment.BaseURL+"/v1/shares", strings.NewReader(genericBody))
	replayReq.Header.Set("Content-Type", "application/json")
	replayReq.Header.Set("Authorization", "Bearer "+login.AccessToken)
	replayReq.Header.Set("Idempotency-Key", "r41-generic-share")
	resp, err = http.DefaultClient.Do(replayReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("generic replay status=%v err=%v", resp, err)
	}
	var replayShared struct {
		ID string `json:"id"`
	}
	replayBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err := json.Unmarshal(replayBytes, &replayShared); err != nil || replayShared.ID != genericShared.ID {
		t.Fatalf("generic replay body=%s err=%v", replayBytes, err)
	}
	resp, _, err = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/shares/"+genericShared.ID, ""))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("generic revoke status=%v err=%v", resp, err)
	}

	uploadPath := "uploaded.txt"
	oldReq, _ := http.NewRequest(http.MethodPut, environment.BaseURL+"/v1/workspaces/"+created.ID+"/files/content?branch=main&path="+url.QueryEscape(uploadPath), strings.NewReader("old"))
	oldReq.Header.Set("Authorization", "Bearer "+login.AccessToken)
	resp, err = http.DefaultClient.Do(oldReq)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("seed upload target status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	uploadPayload := []byte("abcdef")
	sum := sha256.Sum256(uploadPayload)
	uploadHash := hex.EncodeToString(sum[:])
	uploadChunk := func(index int, data string, startByte, endByte, total, chunkSize int) {
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		_ = writer.WriteField("dzuuid", "dropzone-e2e")
		_ = writer.WriteField("dzchunkindex", fmt.Sprintf("%d", index))
		_ = writer.WriteField("dztotalfilesize", fmt.Sprintf("%d", total))
		_ = writer.WriteField("dzchunksize", fmt.Sprintf("%d", chunkSize))
		_ = writer.WriteField("dztotalchunkcount", "2")
		_ = writer.WriteField("dzchunkbyteoffset", fmt.Sprintf("%d", startByte))
		_ = writer.WriteField("sha256", uploadHash)
		filePart, _ := writer.CreateFormFile("file", "uploaded.txt")
		_, _ = filePart.Write([]byte(data))
		_ = writer.Close()
		req, _ := http.NewRequest(http.MethodPost, environment.BaseURL+"/v1/workspaces/"+created.ID+"/files/upload?branch=main&path="+url.QueryEscape(uploadPath), &form)
		req.Header.Set("Authorization", "Bearer "+login.AccessToken)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", startByte, endByte, total))
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			body := []byte{}
			if resp != nil && resp.Body != nil {
				body, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
			t.Fatalf("dropzone upload chunk %d status=%v err=%v body=%s", index, resp, err, body)
		}
		_ = resp.Body.Close()
	}
	uploadChunk(1, "def", 3, 5, 6, 3)
	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID + "/files/content?branch=main&path=" + url.QueryEscape(uploadPath))
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "old" {
		t.Fatalf("old target changed before completion status=%v err=%v body=%s", resp, err, body)
	}
	uploadChunk(0, "abc", 0, 2, 6, 3)
	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID + "/files/content?branch=main&path=" + url.QueryEscape(uploadPath))
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "abcdef" {
		t.Fatalf("uploaded read status=%v err=%v body=%s", resp, err, body)
	}

	resp, body, err = httpClient.PostJSON("/v1/workspaces/"+created.ID+"/branches", map[string]any{"name": "feature", "from": "main"})
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("branch status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID + "/branches")
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "feature") {
		t.Fatalf("branches status=%v err=%v body=%s", resp, err, body)
	}

	resp, body, err = httpClient.PostJSON("/v1/workspaces/reconcile", map[string]any{"computer_id": connected.ComputerID})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("reconcile status=%v err=%v body=%s", resp, err, body)
	}
	var report struct {
		Checked int `json:"checked"`
	}
	if err := json.Unmarshal(body, &report); err != nil || report.Checked != 1 {
		t.Fatalf("reconcile report=%s err=%v", body, err)
	}

	// Deleting the Computer must cascade-delete its Workspaces.
	resp, body, err = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+connected.ComputerID, ""))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete computer status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID)
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cascade workspace get status=%v err=%v body=%s", resp, err, body)
	}
}

func mustRequest(method, target, body string) *http.Request {
	req, _ := http.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}
