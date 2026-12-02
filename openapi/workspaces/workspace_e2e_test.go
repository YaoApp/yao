//go:build e2e

package workspaces_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaoapp/yao/e2e/client"
	"github.com/yaoapp/yao/e2e/env"
	computer "github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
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
	t.Cleanup(func() {
		_, _, _ = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/workspaces/"+created.ID, ""))
	})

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

	uploadPath := url.QueryEscape("uploaded.txt")
	resp, body, err = httpClient.PostJSON("/v1/workspaces/"+created.ID+"/files/upload-init?branch=main&path="+uploadPath, nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("upload init status=%v err=%v body=%s", resp, err, body)
	}
	var upload struct {
		ID string `json:"upload_id"`
	}
	if err := json.Unmarshal(body, &upload); err != nil || upload.ID == "" {
		t.Fatalf("upload init body=%s err=%v", body, err)
	}
	chunkReq, _ := http.NewRequest(http.MethodPut, environment.BaseURL+"/v1/workspaces/"+created.ID+"/files/upload-chunk?upload_id="+url.QueryEscape(upload.ID), strings.NewReader("chunk-data"))
	chunkReq.Header.Set("Authorization", "Bearer "+login.AccessToken)
	resp, err = http.DefaultClient.Do(chunkReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("upload chunk status=%v err=%v", resp, err)
	}
	completeReq, _ := http.NewRequest(http.MethodPost, environment.BaseURL+"/v1/workspaces/"+created.ID+"/files/upload-complete?upload_id="+url.QueryEscape(upload.ID), nil)
	completeReq.Header.Set("Authorization", "Bearer "+login.AccessToken)
	resp, err = http.DefaultClient.Do(completeReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("upload complete status=%v err=%v", resp, err)
	}
	resp, body, err = httpClient.Get("/v1/workspaces/" + created.ID + "/files/content?branch=main&path=" + uploadPath)
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "chunk-data" {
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
