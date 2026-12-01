//go:build e2e

package computers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yaoapp/yao/e2e/client"
	"github.com/yaoapp/yao/e2e/taocloud"
	"github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	taocomputer "github.com/yaoapp/yao/modules/tao/computer"
	"github.com/yaoapp/yao/openapi"
	"github.com/yaoapp/yao/openapi/oauth"
	userpkg "github.com/yaoapp/yao/openapi/user"
)

func TestE2ECloudComputerDeleteReleasesTao(t *testing.T) {
	taoServer := deleteTaoServer
	environment := testEnvironment(t)
	service, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || service == nil {
		t.Fatal("OAuth service is not available")
	}
	provider, err := service.GetUserProvider()
	if err != nil {
		t.Fatal(err)
	}
	admin, err := provider.GetUserByEmail(context.Background(), "admin@e2e.local")
	if err != nil {
		t.Fatal(err)
	}
	userID := fmt.Sprint(admin["user_id"])
	if err := taocomputer.BindKey(context.Background(), userID, taoServer.Token); err != nil {
		t.Fatalf("bind Tao key: %v", err)
	}
	login, err := userpkg.LoginByUserID(userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := client.New(environment.BaseURL)
	httpClient.Token = login.AccessToken

	computers := computer.New()
	create := func(instanceID, name string) *computertypes.Computer {
		item, err := computers.Create(context.Background(), computertypes.CreateComputerRequest{
			InstanceID: instanceID, NodeID: "node-" + name, Name: name,
			ProviderType: "cloud", Scope: computertypes.ScopeUser,
			Visibility: computertypes.VisibilityPrivate, Status: computertypes.StatusProvisioning,
			UserID: userID,
		})
		if err != nil {
			t.Fatalf("create cloud computer: %v", err)
		}
		t.Cleanup(func() {
			if _, err := computers.Get(context.Background(), item.ID); err == nil {
				_ = computers.Delete(context.Background(), item.ID)
			}
		})
		return item
	}

	first := create("inst-delete-ok", "cloud-delete-ok")
	resp, body, err := httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+first.ID, ""))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status=%v err=%v body=%s", resp, err, body)
	}
	if _, err := computers.Get(context.Background(), first.ID); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("computer should be gone, err=%v", err)
	}
	if !hasTaoDeleteRequest(taoServer.Requests(), "/v1/computers/inst-delete-ok") {
		t.Fatal("Tao DELETE was not called")
	}
	resp, body, err = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+first.ID, ""))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("repeat delete status=%v err=%v body=%s", resp, err, body)
	}

	second := create("inst-delete-fail", "cloud-delete-fail")
	taoServer.FailNext(http.MethodDelete, "/v1/computers/", http.StatusServiceUnavailable, "cloud_down")
	resp, body, err = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+second.ID, ""))
	if err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("failed release status=%v err=%v body=%s", resp, err, body)
	}
	if _, err := computers.Get(context.Background(), second.ID); err != nil {
		t.Fatalf("computer must remain after release failure: %v", err)
	}
	resp, body, err = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+second.ID, ""))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("retry delete status=%v err=%v body=%s", resp, err, body)
	}
	if _, err := computers.Get(context.Background(), second.ID); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("computer should be gone after retry, err=%v", err)
	}
}

func hasTaoDeleteRequest(requests []taocloud.RecordedRequest, path string) bool {
	for _, request := range requests {
		if request.Method == http.MethodDelete && request.Path == path {
			return true
		}
	}
	return false
}

func TestE2ECloudDisconnectCancelsTaskKeepsInstance(t *testing.T) {
	taoServer := deleteTaoServer
	environment := testEnvironment(t)
	service, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || service == nil {
		t.Fatal("OAuth service is not available")
	}
	provider, err := service.GetUserProvider()
	if err != nil {
		t.Fatal(err)
	}
	admin, err := provider.GetUserByEmail(context.Background(), "admin@e2e.local")
	if err != nil {
		t.Fatal(err)
	}
	userID := fmt.Sprint(admin["user_id"])
	if err := taocomputer.BindKey(context.Background(), userID, taoServer.Token); err != nil {
		t.Fatalf("bind Tao key: %v", err)
	}
	login, err := userpkg.LoginByUserID(userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := client.New(environment.BaseURL)
	httpClient.Token = login.AccessToken

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	instanceID := "inst-disconnect-" + suffix
	computers := computer.New()
	item, err := computers.Create(context.Background(), computertypes.CreateComputerRequest{
		InstanceID: instanceID, NodeID: "node-disconnect-" + suffix, Name: "cloud disconnect",
		ProviderType: "cloud", Scope: computertypes.ScopeUser,
		Visibility: computertypes.VisibilityPrivate, Status: computertypes.StatusProvisioning,
		UserID: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := computers.Get(context.Background(), item.ID); err == nil {
			_ = computers.Delete(context.Background(), item.ID)
		}
	})

	taskStore := taocomputer.CloudTaskModelStore()
	task := &taocomputer.CloudTask{
		ID: "task_disconnect_" + suffix, Status: taocomputer.TaskStatusRunning, Phase: taocomputer.TaskPhaseProvision,
		DedupeKey: "dedupe-disconnect-" + suffix, ComputerID: item.ID, InstanceID: instanceID,
		UserID: userID, CreatedAt: time.Now().UTC(),
	}
	if err := taskStore.Create(context.Background(), task); err != nil {
		t.Fatalf("create cloud task: %v", err)
	}
	t.Cleanup(func() { _ = taskStore.Delete(context.Background(), task.ID) })

	resp, body, err := httpClient.Do(mustRequest(http.MethodPost, environment.BaseURL+"/v1/computers/"+item.ID+"/disconnect", ""))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("disconnect status=%v err=%v body=%s", resp, err, body)
	}
	got, err := computers.Get(context.Background(), item.ID)
	if err != nil || got.Status != computertypes.StatusDisconnected {
		t.Fatalf("computer after disconnect=%+v err=%v", got, err)
	}
	canceled, err := taskStore.Get(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if canceled.Status != taocomputer.TaskStatusCanceled || canceled.ErrorCode != taocomputer.TaskErrorComputerDisconnected {
		t.Fatalf("task after disconnect=%+v", canceled)
	}
	if hasTaoDeleteRequest(taoServer.Requests(), "/v1/computers/"+instanceID) {
		t.Fatal("Disconnect must retain the provisioning Tao instance")
	}
}

func TestE2ECloudReconnectErrors(t *testing.T) {
	taoServer := deleteTaoServer
	environment := testEnvironment(t)
	service, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || service == nil {
		t.Fatal("OAuth service is not available")
	}
	provider, err := service.GetUserProvider()
	if err != nil {
		t.Fatal(err)
	}
	admin, err := provider.GetUserByEmail(context.Background(), "admin@e2e.local")
	if err != nil {
		t.Fatal(err)
	}
	userID := fmt.Sprint(admin["user_id"])
	if err := taocomputer.BindKey(context.Background(), userID, taoServer.Token); err != nil {
		t.Fatalf("bind Tao key: %v", err)
	}
	login, err := userpkg.LoginByUserID(userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := client.New(environment.BaseURL)
	httpClient.Token = login.AccessToken
	computers := computer.New()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())

	create := func(instanceID, status string) *computertypes.Computer {
		item, err := computers.Create(context.Background(), computertypes.CreateComputerRequest{
			InstanceID: instanceID, NodeID: "node-" + instanceID, Name: instanceID,
			ProviderType: "cloud", Scope: computertypes.ScopeUser,
			Visibility: computertypes.VisibilityPrivate, Status: status, UserID: userID,
		})
		if err != nil {
			t.Fatalf("create cloud computer: %v", err)
		}
		t.Cleanup(func() {
			if _, err := computers.Get(context.Background(), item.ID); err == nil {
				_ = computers.Delete(context.Background(), item.ID)
			}
		})
		return item
	}

	active := create("inst-r33-active-"+suffix, computertypes.StatusProvisioning)
	taskStore := taocomputer.CloudTaskModelStore()
	task := &taocomputer.CloudTask{
		ID: "task_r33_" + suffix, Status: taocomputer.TaskStatusRunning, Phase: taocomputer.TaskPhaseProvision,
		DedupeKey: "dedupe-r33-" + suffix, ComputerID: active.ID, InstanceID: active.InstanceID,
		UserID: userID, CreatedAt: time.Now().UTC(),
	}
	if err := taskStore.Create(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = taskStore.Delete(context.Background(), task.ID) })
	resp, body, err := httpClient.PostJSON("/v1/computers/"+active.ID+"/reconnect", nil)
	if err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("active task reconnect status=%v err=%v body=%s", resp.StatusCode, err, body)
	}

	released := create("inst-r33-missing-"+suffix, computertypes.StatusDisconnected)
	resp, body, err = httpClient.PostJSON("/v1/computers/"+released.ID+"/reconnect", nil)
	if err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("released reconnect status=%v err=%v body=%s", resp.StatusCode, err, body)
	}

	online := create("inst-r33-online-"+suffix, computertypes.StatusOnline)
	resp, body, err = httpClient.PostJSON("/v1/computers/"+online.ID+"/reconnect", nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("online reconnect status=%v err=%v body=%s", resp.StatusCode, err, body)
	}
	var result struct {
		AlreadyOnline bool `json:"already_online"`
	}
	if err := json.Unmarshal(body, &result); err != nil || !result.AlreadyOnline {
		t.Fatalf("online reconnect body=%s err=%v", body, err)
	}
}

func TestE2ECloudDeleteCancelsTaskAndArchivesDedupe(t *testing.T) {
	taoServer := deleteTaoServer
	environment := testEnvironment(t)
	service, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || service == nil {
		t.Fatal("OAuth service is not available")
	}
	provider, err := service.GetUserProvider()
	if err != nil {
		t.Fatal(err)
	}
	admin, err := provider.GetUserByEmail(context.Background(), "admin@e2e.local")
	if err != nil {
		t.Fatal(err)
	}
	userID := fmt.Sprint(admin["user_id"])
	if err := taocomputer.BindKey(context.Background(), userID, taoServer.Token); err != nil {
		t.Fatalf("bind Tao key: %v", err)
	}
	login, err := userpkg.LoginByUserID(userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := client.New(environment.BaseURL)
	httpClient.Token = login.AccessToken

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	instanceID := "inst-delete-task-" + suffix
	computers := computer.New()
	item, err := computers.Create(context.Background(), computertypes.CreateComputerRequest{
		InstanceID: instanceID, NodeID: "node-delete-task-" + suffix, Name: "delete task",
		ProviderType: "cloud", Scope: computertypes.ScopeUser,
		Visibility: computertypes.VisibilityPrivate, Status: computertypes.StatusProvisioning,
		UserID: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	taskStore := taocomputer.CloudTaskModelStore()
	task := &taocomputer.CloudTask{
		ID: "task_delete_" + suffix, Status: taocomputer.TaskStatusRunning, Phase: taocomputer.TaskPhaseProvision,
		DedupeKey: "dedupe-delete-" + suffix, ComputerID: item.ID, InstanceID: instanceID,
		UserID: userID, CreatedAt: time.Now().UTC(),
	}
	if err := taskStore.Create(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = taskStore.Delete(context.Background(), task.ID) })

	resp, body, err := httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+item.ID, ""))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status=%v err=%v body=%s", resp, err, body)
	}
	if _, err := computers.Get(context.Background(), item.ID); !errors.Is(err, computer.ErrNotFound) {
		t.Fatalf("computer should be gone: %v", err)
	}
	canceled, err := taskStore.Get(context.Background(), task.ID)
	if err != nil || canceled.Status != taocomputer.TaskStatusCanceled {
		t.Fatalf("task after delete=%+v err=%v", canceled, err)
	}
	if !strings.HasPrefix(canceled.DedupeKey, "closed:") {
		t.Fatalf("dedupe not archived: %+v", canceled)
	}
	if !hasTaoDeleteRequest(taoServer.Requests(), "/v1/computers/"+instanceID) {
		t.Fatal("Tao instance was not released")
	}
}

func TestE2ECloudProviderErrorContract(t *testing.T) {
	taoServer := deleteTaoServer
	environment := testEnvironment(t)
	service, ok := openapi.Server.OAuth.(*oauth.Service)
	if !ok || service == nil {
		t.Fatal("OAuth service is not available")
	}
	provider, err := service.GetUserProvider()
	if err != nil {
		t.Fatal(err)
	}
	admin, err := provider.GetUserByEmail(context.Background(), "admin@e2e.local")
	if err != nil {
		t.Fatal(err)
	}
	userID := fmt.Sprint(admin["user_id"])
	if err := taocomputer.BindKey(context.Background(), userID, taoServer.Token); err != nil {
		t.Fatalf("bind Tao key: %v", err)
	}
	login, err := userpkg.LoginByUserID(userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := client.New(environment.BaseURL)
	httpClient.Token = login.AccessToken

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	computers := computer.New()
	create := func(instanceID, name, status string) *computertypes.Computer {
		item, err := computers.Create(context.Background(), computertypes.CreateComputerRequest{
			InstanceID: instanceID, NodeID: "node-" + name, Name: name,
			ProviderType: "cloud", Scope: computertypes.ScopeUser,
			Visibility: computertypes.VisibilityPrivate, Status: status,
			UserID: userID,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := computers.Get(context.Background(), item.ID); err == nil {
				_ = computers.Delete(context.Background(), item.ID)
			}
		})
		return item
	}

	reconnectItem := create("inst-r39-402-"+suffix, "r39-reconnect-402", computertypes.StatusDisconnected)
	taoServer.FailNext(http.MethodGet, "/v1/computers/"+reconnectItem.InstanceID, http.StatusPaymentRequired, "insufficient_credit")
	resp, body, err := httpClient.PostJSON("/v1/computers/"+reconnectItem.ID+"/reconnect", nil)
	if err != nil || resp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("reconnect status=%v err=%v body=%s", resp.StatusCode, err, body)
	}
	var reconnectErr struct {
		Code     string `json:"error"`
		Provider struct {
			Status  int    `json:"status"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"provider"`
		InstanceID string `json:"instance_id"`
	}
	if err := json.Unmarshal(body, &reconnectErr); err != nil {
		t.Fatal(err)
	}
	if reconnectErr.Code != taocomputer.ProviderErrorInsufficientCredit ||
		reconnectErr.Provider.Status != http.StatusPaymentRequired ||
		reconnectErr.Provider.Code != "insufficient_credit" ||
		reconnectErr.InstanceID != reconnectItem.InstanceID {
		t.Fatalf("reconnect error body=%s", body)
	}

	releaseItem := create("inst-r39-release-"+suffix, "r39-release-402", computertypes.StatusProvisioning)
	taoServer.FailNext(http.MethodDelete, "/v1/computers/"+releaseItem.InstanceID, http.StatusPaymentRequired, "insufficient_credit")
	resp, body, err = httpClient.Do(mustRequest(http.MethodDelete, environment.BaseURL+"/v1/computers/"+releaseItem.ID, ""))
	if err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("release status=%v err=%v body=%s", resp.StatusCode, err, body)
	}
	var releaseErr struct {
		Code     string `json:"error"`
		Provider struct {
			Status  int    `json:"status"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"provider"`
		InstanceID string `json:"instance_id"`
	}
	if err := json.Unmarshal(body, &releaseErr); err != nil {
		t.Fatal(err)
	}
	if releaseErr.Code != taocomputer.ProviderErrorReleaseFailed ||
		releaseErr.Provider.Status != http.StatusPaymentRequired ||
		releaseErr.Provider.Code != "insufficient_credit" ||
		releaseErr.InstanceID != releaseItem.InstanceID {
		t.Fatalf("release error body=%s", body)
	}
	if _, err := computers.Get(context.Background(), releaseItem.ID); err != nil {
		t.Fatalf("computer must remain after release failure: %v", err)
	}
}
