//go:build e2e

package computers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/yaoapp/yao/e2e/client"
	"github.com/yaoapp/yao/modules/computer"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	taocomputer "github.com/yaoapp/yao/modules/tao/computer"
	"github.com/yaoapp/yao/openapi"
	"github.com/yaoapp/yao/openapi/oauth"
	userpkg "github.com/yaoapp/yao/openapi/user"
)

func TestE2ECloudComputerStatusIsLive(t *testing.T) {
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

	taoClient := taocomputer.NewClient(taoServer.URL())
	instance, err := taoClient.Create(context.Background(), taoServer.Token, taocomputer.CreateInstanceRequest{
		Resource: "flex-2c2g", Region: "bj-cn", Name: "live status", BillingUnit: "HOUR",
		RequestParams: map[string]any{"image": "tao-base-1.0"},
		SSH:           &taocomputer.SSHRequest{PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI user@host"},
	})
	if err != nil {
		t.Fatalf("create mock Tao instance: %v", err)
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	computers := computer.New()
	item, err := computers.Create(context.Background(), computertypes.CreateComputerRequest{
		InstanceID: instance.InstanceID, NodeID: "node-live-status-" + suffix, Name: "live status",
		ProviderType: "cloud", Scope: computertypes.ScopeUser,
		Visibility: computertypes.VisibilityPrivate, Status: computertypes.StatusOnline,
		UserID: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = computers.DeleteRecord(context.Background(), item.ID) })

	resp, body, err := httpClient.Do(mustRequest(http.MethodGet, environment.BaseURL+"/v1/computers/"+item.ID, ""))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("get computer status=%v err=%v body=%s", resp, err, body)
	}
	var got struct {
		Status         string `json:"status"`
		ProviderStatus string `json:"provider_status"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != computertypes.StatusOnline || got.ProviderStatus != "running" {
		t.Fatalf("live running status=%+v body=%s", got, body)
	}

	graceExpires := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)
	taoServer.SetInstanceArrears(instance.InstanceID, graceExpires)
	resp, body, err = httpClient.Do(mustRequest(http.MethodGet, environment.BaseURL+"/v1/computers/"+item.ID+"/status", ""))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status endpoint=%v err=%v body=%s", resp, err, body)
	}
	var live struct {
		Status            string     `json:"status"`
		ProviderStatus    string     `json:"provider_status"`
		ProviderLastError string     `json:"provider_last_error"`
		ProviderExpiresAt *time.Time `json:"provider_expires_at"`
	}
	if err := json.Unmarshal(body, &live); err != nil {
		t.Fatal(err)
	}
	if live.Status != computertypes.StatusSuspended || live.ProviderStatus != "stopped" || live.ProviderLastError != "insufficient_credit" {
		t.Fatalf("live stopped status=%+v body=%s", live, body)
	}
	if live.ProviderExpiresAt == nil || !live.ProviderExpiresAt.Equal(graceExpires) {
		t.Fatalf("provider_expires_at=%v want=%v body=%s", live.ProviderExpiresAt, graceExpires, body)
	}
}

func TestE2ECloudReconnectInstanceErrorProvider(t *testing.T) {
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

	taoClient := taocomputer.NewClient(taoServer.URL())
	instance, err := taoClient.Create(context.Background(), taoServer.Token, taocomputer.CreateInstanceRequest{
		Resource: "flex-2c2g", Region: "bj-cn", Name: "reconnect provider error", BillingUnit: "HOUR",
		RequestParams: map[string]any{"image": "tao-base-1.0"},
		SSH:           &taocomputer.SSHRequest{PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI user@host"},
	})
	if err != nil {
		t.Fatal(err)
	}
	taoServer.SetInstanceStatus(instance.InstanceID, "error", "insufficient_credit")
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	computers := computer.New()
	item, err := computers.Create(context.Background(), computertypes.CreateComputerRequest{
		InstanceID: instance.InstanceID, NodeID: "node-reconnect-provider-" + suffix, Name: "reconnect provider",
		ProviderType: "cloud", Scope: computertypes.ScopeUser,
		Visibility: computertypes.VisibilityPrivate, Status: computertypes.StatusDisconnected,
		UserID: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = computers.DeleteRecord(context.Background(), item.ID) })

	resp, body, err := httpClient.PostJSON("/v1/computers/"+item.ID+"/reconnect", nil)
	if err != nil || resp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("reconnect status=%v err=%v body=%s", resp.StatusCode, err, body)
	}
	var got struct {
		Code     string `json:"error"`
		Provider struct {
			Status  int    `json:"status"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"provider"`
		InstanceID string `json:"instance_id"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Code != taocomputer.ProviderErrorInsufficientCredit ||
		got.Provider.Status != http.StatusPaymentRequired ||
		got.Provider.Code != "insufficient_credit" ||
		got.InstanceID != instance.InstanceID {
		t.Fatalf("reconnect error body=%s", body)
	}
}
