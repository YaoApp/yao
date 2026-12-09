package computers

import (
	"context"
	"errors"
	"testing"
	"time"

	computertypes "github.com/yaoapp/yao/modules/computer/types"
)

type fakeCloudStatusReader struct {
	status *computertypes.CloudStatus
	err    error
	calls  int
	seen   *computertypes.Computer
}

func (f *fakeCloudStatusReader) CloudStatus(_ context.Context, computer *computertypes.Computer) (*computertypes.CloudStatus, error) {
	f.calls++
	f.seen = computer
	return f.status, f.err
}

func TestApplyCloudStatus(t *testing.T) {
	expires := time.Now().UTC().Add(72 * time.Hour)
	cases := []struct {
		name          string
		local         string
		provider      string
		want          string
		wantProvider  string
		wantLastError string
	}{
		{name: "running", local: computertypes.StatusProvisioning, provider: "running", want: computertypes.StatusOnline, wantProvider: "running"},
		{name: "stopped", local: computertypes.StatusOnline, provider: "stopped", want: computertypes.StatusSuspended, wantProvider: "stopped", wantLastError: "insufficient_credit"},
		{name: "pending", local: computertypes.StatusOffline, provider: "pending", want: computertypes.StatusProvisioning, wantProvider: "pending"},
		{name: "error", local: computertypes.StatusOnline, provider: "error", want: computertypes.StatusError, wantProvider: "error"},
		{name: "deleted", local: computertypes.StatusOnline, provider: "deleted", want: computertypes.StatusReleased, wantProvider: "deleted"},
		{name: "preserve disconnected", local: computertypes.StatusDisconnected, provider: "running", want: computertypes.StatusDisconnected, wantProvider: "running"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := &fakeCloudStatusReader{status: &computertypes.CloudStatus{
				Status: tc.provider, LastError: tc.wantLastError, ExpiresAt: &expires,
			}}
			handler := &Handler{CloudStatus: reader}
			item := &computertypes.Computer{
				ID: "cmp_1", InstanceID: "inst_1", ProviderType: "cloud", Status: tc.local,
			}
			got := handler.applyCloudStatus(context.Background(), item)
			if got.Status != tc.want || got.ProviderStatus != tc.wantProvider {
				t.Fatalf("status=%s provider=%s want=%s/%s", got.Status, got.ProviderStatus, tc.want, tc.wantProvider)
			}
			if tc.wantLastError != "" && got.ProviderLastError != tc.wantLastError {
				t.Fatalf("last_error=%q", got.ProviderLastError)
			}
			if got.ProviderExpiresAt == nil || !got.ProviderExpiresAt.Equal(expires) {
				t.Fatalf("expires_at=%v", got.ProviderExpiresAt)
			}
			if reader.calls != 1 {
				t.Fatalf("reader calls=%d", reader.calls)
			}
		})
	}
}

func TestApplyCloudStatusFallbackAndLocal(t *testing.T) {
	reader := &fakeCloudStatusReader{err: errors.New("tao 402")}
	handler := &Handler{CloudStatus: reader}
	item := &computertypes.Computer{ID: "cmp_1", InstanceID: "inst_1", ProviderType: "cloud", Status: computertypes.StatusOnline}
	got := handler.applyCloudStatus(context.Background(), item)
	if got.Status != computertypes.StatusOnline || got.ProviderStatus != "" {
		t.Fatalf("fallback computer=%+v", got)
	}
	local := &computertypes.Computer{ID: "cmp_2", ProviderType: "local", Status: computertypes.StatusOnline}
	got = handler.applyCloudStatus(context.Background(), local)
	if got.Status != computertypes.StatusOnline || reader.calls != 1 {
		t.Fatalf("local computer=%+v calls=%d", got, reader.calls)
	}
}
