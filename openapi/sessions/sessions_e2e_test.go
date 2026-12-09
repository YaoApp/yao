//go:build e2e

package sessions_test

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

	"github.com/gorilla/websocket"
	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/config"
	"github.com/yaoapp/yao/e2e/client"
	"github.com/yaoapp/yao/e2e/env"
	"github.com/yaoapp/yao/llm"
	yaomodel "github.com/yaoapp/yao/model"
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
		t.Fatalf("create env: %v", sharedErr)
	}
	return sharedEnv
}
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func prepareLLMForE2E(t *testing.T) {
	deepseek, openai := os.Getenv("DEEPSEEK_API_KEY"), os.Getenv("OPENAI_API_KEY")
	if deepseek == "" && openai == "" {
		return
	}
	if err := yaomodel.Load(config.Conf); err != nil {
		t.Fatalf("load models: %v", err)
	}
	if deepseek != "" {
		id, err := llm.CreateProvider(&llm.Provider{Name: "DeepSeek E2E", ProviderID: llm.ProviderDeepSeek, API: llm.APIOpenAICompletions, BaseURL: "https://api.deepseek.com", APIKey: deepseek, Enabled: true, Status: "connected", Scope: llm.ScopeSystem})
		if err != nil {
			t.Fatalf("create deepseek provider: %v", err)
		}
		if _, err := llm.CreateModel(&llm.Model{ProviderRef: id, ModelID: "deepseek-flash", Name: "DeepSeek Flash", Type: llm.ModelTypeChat, Family: "deepseek", Enabled: true}); err != nil {
			t.Fatalf("create deepseek model: %v", err)
		}
	}
	if openai != "" {
		id, err := llm.CreateProvider(&llm.Provider{Name: "OpenAI E2E", ProviderID: llm.ProviderOpenAI, API: llm.APIOpenAICompletions, BaseURL: "https://api.openai.com", APIKey: openai, Enabled: true, Status: "connected", Scope: llm.ScopeSystem})
		if err != nil {
			t.Fatalf("create openai provider: %v", err)
		}
		if _, err := llm.CreateModel(&llm.Model{ProviderRef: id, ModelID: "gpt-realtime-mini", Name: "GPT Realtime Mini", Type: llm.ModelTypeChat, Family: "gpt-realtime", Enabled: true}); err != nil {
			t.Fatalf("create openai model: %v", err)
		}
		if _, err := llm.CreateModel(&llm.Model{ProviderRef: id, ModelID: "gpt-4o-mini", Name: "GPT-4o mini", Type: llm.ModelTypeChat, Family: "gpt-4o", Enabled: true}); err != nil {
			t.Fatalf("create openai chat model: %v", err)
		}
	}
	if err := llm.Init(); err != nil {
		t.Fatalf("init llm: %v", err)
	}
}

func TestE2ESessionHTTPLifecycle(t *testing.T) {
	environment := testEnvironment(t)
	prepareLLMForE2E(t)
	service, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || service == nil {
		t.Fatal("oauth service unavailable")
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
	userProvider, err := service.GetUserProvider()
	if err != nil {
		t.Fatal(err)
	}
	teamID, err := userProvider.CreateTeam(ctx, maps.MapStrAny{"name": "Session E2E Team", "owner_id": userID, "role_id": "team:owner"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := userProvider.AddMember(ctx, teamID, userID, "team:owner", userID); err != nil {
		t.Fatalf("add owner member: %v", err)
	}
	if err := userProvider.UpdateMember(ctx, teamID, userID, maps.MapStrAny{"status": "active"}); err != nil {
		t.Fatalf("activate owner member: %v", err)
	}
	t.Cleanup(func() { _ = userProvider.DeleteTeam(context.Background(), teamID) })
	login, err := userpkg.LoginWithOptions(userID, teamID, &userpkg.LoginContext{Scopes: []string{
		"chat:sessions:read:all", "chat:sessions:write:all", "chat:sessions:delete:all",
		"chat:sessions:read:own", "chat:sessions:write:own", "chat:sessions:delete:own",
		"chat:sessions:read:team", "chat:sessions:write:team", "chat:sessions:delete:team",
		"workspace:workspaces:read:all", "workspace:workspaces:write:all", "workspace:workspaces:delete:all", "workspace:workspaces:files:all",
		"computer:computers:read:all", "computer:computers:write:all", "computer:computers:use:all",
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	computers := computer.New().WithTokens(service)
	connected, err := computers.Connect(ctx, computertypes.ConnectRequest{Name: "Session E2E Computer", Visibility: computertypes.VisibilityPrivate, Scope: computertypes.ScopeUser, UserID: userID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = computers.Delete(context.Background(), connected.ComputerID) })
	server, err := taipkg.NewServer(taipkg.Config{TransportPort: freePort(t), OAuth: service, Observer: &taipkg.ComputerObserver{Computers: computers}})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	dataDir := filepath.Join(environment.RunDir, "tai-e2e")
	_ = os.MkdirAll(dataDir, 0o755)
	cmd := exec.Command(environment.TaiBin, "start", "--node-id", connected.NodeID, "--node-token", connected.NodeToken, "--server", environment.BaseURL, "--data", dataDir, "--log-level", "debug", "--log-file", filepath.Join(dataDir, "tai.log"))
	cmd.Env = append(os.Environ(), "TAI_HOME="+filepath.Join(dataDir, "home"))
	cmd.Dir = dataDir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	deadline := time.Now().Add(20 * time.Second)
	for {
		item, err := computers.Get(ctx, connected.ComputerID)
		if err == nil && item != nil && item.Status == computertypes.StatusOnline {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Tai node did not register: %+v", item)
		}
		time.Sleep(100 * time.Millisecond)
	}

	httpClient := client.New(environment.BaseURL)
	httpClient.Token = login.AccessToken

	if os.Getenv("DEEPSEEK_API_KEY") != "" || os.Getenv("OPENAI_API_KEY") != "" {
		resp, body, err := httpClient.Get("/v1/llm/models")
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("llm models status=%v err=%v body=%s", resp, err, body)
		}
		if !strings.Contains(string(body), `"model_id"`) || strings.Contains(string(body), `"api_key"`) || strings.Contains(string(body), `"base_url"`) {
			t.Fatalf("unexpected llm models body: %s", body)
		}
		resp, body, err = httpClient.Get("/v1/llm/providers")
		if err != nil || resp.StatusCode != http.StatusOK || strings.Contains(string(body), `"api_key"`) {
			t.Fatalf("llm providers status=%v err=%v body=%s", resp, err, body)
		}
		var providers struct {
			Data []struct {
				ID int `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &providers); err != nil || len(providers.Data) == 0 {
			t.Fatalf("decode providers err=%v body=%s", err, body)
		}
		resp, body, err = httpClient.Get(fmt.Sprintf("/v1/llm/providers/%d/models", providers.Data[0].ID))
		if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"model_id"`) || strings.Contains(string(body), `"api_key"`) {
			t.Fatalf("llm provider models status=%v err=%v body=%s", resp, err, body)
		}
		resp, body, err = httpClient.Get("/v1/llm/roles")
		if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"data"`) {
			t.Fatalf("llm roles status=%v err=%v body=%s", resp, err, body)
		}
	}
	resp, body, err := httpClient.PostJSON("/v1/workspaces", map[string]any{"name": "Session E2E Workspace", "computer_id": connected.ComputerID})
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("workspace status=%v err=%v body=%s", resp, err, body)
	}
	var ws struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &ws); err != nil || ws.ID == "" {
		t.Fatalf("workspace body=%s err=%v", body, err)
	}
	t.Cleanup(func() { _, _, _ = httpClient.Do(mustDelete(environment.BaseURL + "/v1/workspaces/" + ws.ID)) })
	sessionModel := ""
	if os.Getenv("OPENAI_API_KEY") != "" {
		sessionModel = "gpt-4o-mini"
	} else if os.Getenv("DEEPSEEK_API_KEY") != "" && os.Getenv("DEEPSEEK_API_PROXY") == "" {
		sessionModel = "deepseek-flash"
	}
	resp, body, err = httpClient.PostJSON("/v1/sessions", map[string]any{"title": "E2E Session", "computer_id": connected.ComputerID, "workspace_id": ws.ID, "model": sessionModel, "effort": "balanced"})
	if err != nil || (resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK) {
		t.Fatalf("create session status=%v err=%v body=%s", resp, err, body)
	}
	var created struct {
		Session struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"session"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.Session.ID == "" {
		t.Fatalf("session body=%s err=%v", body, err)
	}

	if sessionModel != "" {
		header := http.Header{}
		header.Set("Authorization", "Bearer "+login.AccessToken)
		ctrlURL := strings.Replace(environment.BaseURL, "http", "ws", 1) + "/v1/sessions/" + created.Session.ID + "/ctrl"
		ctrlConn, _, err := websocket.DefaultDialer.Dial(ctrlURL, header)
		if err != nil {
			t.Fatalf("ctrl ws prompt: %v", err)
		}
		defer ctrlConn.Close()
		if err := ctrlConn.WriteJSON(map[string]any{"kind": "prompt", "data": map[string]any{"message": "Reply with exactly: session-ok"}}); err != nil {
			t.Fatal(err)
		}
		_ = ctrlConn.SetReadDeadline(time.Now().Add(15 * time.Second))
		var first map[string]any
		if err := ctrlConn.ReadJSON(&first); err == nil {
			t.Logf("ctrl prompt response: %+v", first)
		} else {
			t.Logf("ctrl prompt read: %v", err)
		}
		dataURL := strings.Replace(environment.BaseURL, "http", "ws", 1) + "/v1/sessions/" + created.Session.ID + "/data"
		dataConn, _, err := websocket.DefaultDialer.Dial(dataURL, header)
		if err != nil {
			t.Fatalf("data ws: %v", err)
		}
		defer dataConn.Close()
		_ = dataConn.SetReadDeadline(time.Now().Add(90 * time.Second))
		completed := false
		for !completed {
			var frame map[string]any
			if err := dataConn.ReadJSON(&frame); err != nil {
				t.Fatalf("data frame: %v", err)
			}
			if frame["kind"] == "state_update" {
				data, _ := frame["data"].(map[string]any)
				state, _ := data["state"].(string)
				if state == "idle" {
					completed = true
				}
			}
		}
		_ = ctrlConn.Close()
		_ = dataConn.Close()
	}
	if os.Getenv("OPENAI_API_KEY") != "" && os.Getenv("YAO_E2E_REALTIME") == "1" {
		realtimeURL := strings.Replace(environment.BaseURL, "http", "ws", 1) + "/v1/sessions/" + created.Session.ID + "/ctrl"
		header := http.Header{}
		header.Set("Authorization", "Bearer "+login.AccessToken)
		rtConn, _, err := websocket.DefaultDialer.Dial(realtimeURL, header)
		if err != nil {
			t.Fatalf("realtime ctrl: %v", err)
		}
		defer rtConn.Close()
		if err := rtConn.WriteJSON(map[string]any{"kind": "start_realtime", "data": map[string]any{
			"providers": map[string]any{"primary": map[string]any{"provider_id": "openai", "model": "gpt-realtime-mini"}},
			"audio":     map[string]any{"input_format": "pcm16", "output_format": "pcm16", "sample_rate": 24000, "channels": 1, "voice": "alloy"},
		}}); err != nil {
			t.Fatal(err)
		}
		_ = rtConn.SetReadDeadline(time.Now().Add(45 * time.Second))
		started := false
		for !started {
			var frame map[string]any
			if err := rtConn.ReadJSON(&frame); err != nil {
				t.Fatalf("realtime started: %v", err)
			}
			if frame["kind"] == "realtime.error" {
				t.Fatalf("realtime error: %+v", frame)
			}
			if frame["kind"] == "realtime.started" {
				data, _ := frame["data"].(map[string]any)
				if data["audio_channel_id"] == nil {
					t.Fatalf("realtime.started missing audio_channel_id: %+v", frame)
				}
				started = true
			}
		}
		if err := rtConn.WriteJSON(map[string]any{"kind": "stop_realtime"}); err != nil {
			t.Fatal(err)
		}
		stopped := false
		for !stopped {
			var frame map[string]any
			if err := rtConn.ReadJSON(&frame); err != nil {
				t.Fatalf("realtime stopped: %v", err)
			}
			if frame["kind"] == "realtime.stopped" {
				stopped = true
			}
		}
		realtimeModel := model.Select("__yao.session_realtime")
		if realtimeModel == nil {
			t.Fatal("session_realtime model missing")
		}
		rows, err := realtimeModel.Get(model.QueryParam{Wheres: []model.QueryWhere{{Column: "session_id", Value: created.Session.ID}}})
		if err != nil || len(rows) == 0 {
			t.Fatalf("session_realtime rows=%v err=%v", rows, err)
		}
		if status := fmt.Sprint(rows[0]["status"]); status != "stopped" && status != "error" {
			t.Fatalf("realtime status=%s", status)
		}
		if params := fmt.Sprint(rows[0]["request_params"]); strings.Contains(params, "api_key") {
			t.Fatalf("realtime request_params leaked api_key")
		}
		snapshotModel := model.Select("__yao.session_realtime_snapshots")
		if snapshotModel == nil {
			t.Fatal("session_realtime_snapshots model missing")
		}
		snaps, err := snapshotModel.Get(model.QueryParam{Wheres: []model.QueryWhere{{Column: "session_id", Value: created.Session.ID}}})
		if err != nil || len(snaps) < 2 {
			t.Fatalf("realtime snapshots=%d err=%v", len(snaps), err)
		}
		_ = rtConn.Close()
	}

	resp, body, err = httpClient.Get("/v1/sessions?page=1&page_size=10")
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), created.Session.ID) {
		t.Fatalf("list status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = httpClient.Get("/v1/sessions/" + created.Session.ID + "/branches")
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), created.Session.ID) {
		t.Fatalf("branches status=%v err=%v body=%s", resp, err, body)
	}
	resp, body, err = httpClient.Get("/v1/sessions/" + created.Session.ID + "/turns")
	if err != nil || resp.StatusCode != http.StatusOK || (sessionModel != "" && !strings.Contains(string(body), "turn_id")) {
		t.Fatalf("turns status=%v err=%v body=%s", resp, err, body)
	}
	wsURL := strings.Replace(environment.BaseURL, "http", "ws", 1) + "/v1/sessions/" + created.Session.ID + "/ctrl"
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+login.AccessToken)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatalf("ctrl ws: %v", err)
	}
	if err := conn.WriteJSON(map[string]any{"kind": "read", "data": map[string]any{"limit": 10}}); err != nil {
		t.Fatal(err)
	}
	var frame map[string]any
	if err := conn.ReadJSON(&frame); err != nil || frame["kind"] != "read_complete" {
		t.Fatalf("ctrl frame=%+v err=%v", frame, err)
	}
	_ = conn.Close()
	attachmentURL := environment.BaseURL + "/v1/workspaces/" + ws.ID + "/files/content?branch=" + created.Session.ID + "&path=" + url.QueryEscape(".attachments/note.txt")
	attachReq, _ := http.NewRequest(http.MethodPut, attachmentURL, strings.NewReader("session attachment"))
	attachReq.Header.Set("Authorization", "Bearer "+login.AccessToken)
	attachResp, err := http.DefaultClient.Do(attachReq)
	if err != nil || attachResp.StatusCode != http.StatusNoContent {
		t.Fatalf("attachment status=%v err=%v", attachResp, err)
	}
	resp, _, err = httpClient.Do(mustDelete(environment.BaseURL + "/v1/sessions/" + created.Session.ID))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status=%v err=%v", resp, err)
	}
}

func mustDelete(url string) *http.Request {
	req, _ := http.NewRequest(http.MethodDelete, url, nil)
	return req
}
