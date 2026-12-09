//go:build e2e

package workspace_test

import (
	"context"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaoapp/yao/e2e/env"
	computer "github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	workspace "github.com/yaoapp/yao/modules/workspace"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
	"github.com/yaoapp/yao/openapi"
	"github.com/yaoapp/yao/openapi/oauth"
	openapiworkspaces "github.com/yaoapp/yao/openapi/workspaces"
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

func TestE2EWorkspaceLifecycleFSAndBranches(t *testing.T) {
	environment := testEnvironment(t)
	oauthSvc, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || oauthSvc == nil {
		t.Fatalf("unexpected OAuth service %T", openapi.Server.OAuth)
	}
	ctx := context.Background()
	userID := "user_workspace_e2e"
	computers := computer.New().WithTokens(oauthSvc)
	connected, err := computers.Connect(ctx, computertypes.ConnectRequest{
		Name: "Workspace E2E Computer", Visibility: computertypes.VisibilityPrivate,
		Scope: computertypes.ScopeUser, UserID: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = computers.Delete(context.Background(), connected.ComputerID) })

	transportPort := freePort(t)
	server, err := taipkg.NewServer(taipkg.Config{
		TransportPort: transportPort, OAuth: oauthSvc,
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
		"--node-id", connected.NodeID,
		"--node-token", connected.NodeToken,
		"--server", environment.BaseURL,
		"--data", dataDir,
		"--log-level", "debug",
		"--log-file", filepath.Join(dataDir, "tai.log"),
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

	access := openapiworkspaces.NewAccess(grant.New(), computers)
	service := workspace.New().WithAccess(access).WithComputers(computers).WithRuntime(taipkg.NewWorkspaceRuntime())
	principal := workspace.Principal{UserID: userID}
	createReq := wstypes.CreateRequest{
		Name: "Workspace E2E", ComputerID: connected.ComputerID, Scope: wstypes.ScopeUser,
		Visibility: wstypes.VisibilityPrivate,
	}
	createOpts := workspace.CreateOptions{IdempotencyKey: "workspace-e2e-idem", RequestHash: workspace.RequestHash(createReq)}
	created, err := service.Create(ctx, principal, createReq, createOpts)
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	ws := created.Workspace
	t.Cleanup(func() { _ = service.Delete(context.Background(), principal, ws.ID) })
	if !created.Created || ws.RemoteID == "" || ws.Status != wstypes.StatusActive {
		t.Fatalf("created=%+v", created)
	}
	replayed, err := service.Create(ctx, principal, createReq, createOpts)
	if err != nil || replayed.Created || replayed.Workspace.ID != ws.ID {
		t.Fatalf("idempotent replay=%+v err=%v", replayed, err)
	}

	page, err := service.List(ctx, principal, wstypes.Filter{ComputerID: connected.ComputerID})
	if err != nil || page.Total != 1 || page.Data[0].ID != ws.ID {
		t.Fatalf("list=%+v err=%v", page, err)
	}
	if _, err := service.Get(ctx, workspace.Principal{UserID: "other"}, ws.ID); err == nil {
		t.Fatal("expected foreign principal to be rejected")
	}

	handle, err := service.Open(ctx, principal, ws.ID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessWrite})
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	writer, err := handle.Create("src/hello.txt")
	if err != nil {
		_ = handle.Close()
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, "hello workspace"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	renamed := "Workspace E2E Renamed"
	updated, err := service.Update(ctx, principal, ws.ID, wstypes.UpdateRequest{Name: &renamed})
	if err != nil || updated.Name != renamed {
		t.Fatalf("update workspace=%+v err=%v", updated, err)
	}
	systemHandle, err := service.OpenSystem(ctx, ws.ID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessRead})
	if err != nil {
		t.Fatalf("open system handle: %v", err)
	}
	if _, err := fs.Stat(systemHandle, "src/hello.txt"); err != nil {
		t.Fatalf("system stat: %v", err)
	}
	rootEntries, err := fs.ReadDir(systemHandle, ".")
	if err != nil {
		t.Fatalf("system root readdir err=%v", err)
	}
	foundSrc := false
	for _, entry := range rootEntries {
		if entry.Name() == "src" && entry.IsDir() {
			foundSrc = true
		}
	}
	if !foundSrc {
		t.Fatalf("system root readdir entries=%v", rootEntries)
	}
	entries, err := fs.ReadDir(systemHandle, "src")
	if err != nil || len(entries) != 1 || entries[0].Name() != "hello.txt" {
		t.Fatalf("system readdir entries=%v err=%v", entries, err)
	}
	_ = systemHandle.Close()
	data, err := fs.ReadFile(handle, "src/hello.txt")
	if err != nil || string(data) != "hello workspace" {
		t.Fatalf("read data=%q err=%v", data, err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}

	main, err := service.Open(ctx, principal, ws.ID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessWrite})
	if err != nil {
		t.Fatal(err)
	}
	branch, err := main.CreateBranch(ctx, "feature", "main", nil)
	if err != nil {
		_ = main.Close()
		t.Fatalf("create branch: %v", err)
	}
	branchWriter, err := branch.FS().Create("feature.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(branchWriter, "feature")
	if err := branchWriter.Close(); err != nil {
		t.Fatal(err)
	}
	commit, err := branch.Commit(ctx, "feature commit")
	if err != nil {
		_ = main.Close()
		t.Fatalf("commit branch: %v", err)
	}
	if commit == nil || commit.ID == "" {
		t.Fatalf("empty commit: %+v", commit)
	}
	branches, err := main.ListBranches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range branches {
		if item.Name == "feature" {
			found = true
		}
	}
	if !found {
		t.Fatalf("feature branch not found: %+v", branches)
	}
	_ = main.Close()

	fileHandle, err := service.Open(ctx, principal, ws.ID, workspace.OpenOptions{Branch: "main", Mode: workspace.AccessRead})
	if err != nil {
		t.Fatal(err)
	}
	stat, err := fs.Stat(fileHandle, "src/hello.txt")
	if err != nil || stat.IsDir() || stat.Size() != int64(len("hello workspace")) {
		t.Fatalf("stat=%+v err=%v", stat, err)
	}
	_ = fileHandle.Close()

	secondReq := wstypes.CreateRequest{Name: "Workspace E2E Second", ComputerID: connected.ComputerID}
	second, err := service.Create(ctx, principal, secondReq, workspace.CreateOptions{})
	if err != nil {
		t.Fatalf("create second workspace: %v", err)
	}
	if second.Workspace.ID == "" {
		t.Fatal("empty second workspace id")
	}
	if count, err := service.CountByComputer(ctx, connected.ComputerID); err != nil || count < 2 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	result, err := service.DeleteByComputer(ctx, principal, connected.ComputerID, wstypes.CascadeOptions{})
	if err != nil || result.Deleted < 2 || result.RuntimeFailed != 0 {
		t.Fatalf("cascade result=%+v err=%v", result, err)
	}
	if _, err := service.Get(ctx, principal, ws.ID); err == nil {
		t.Fatal("workspace still exists after cascade delete")
	}
}
