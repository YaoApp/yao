package share

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
)

type fakeModelAPI struct {
	rows      []maps.MapStr
	insert    []string
	update    maps.MapStrAny
	findErr   error
	getErr    error
	insertErr error
	updateErr error
}

func (f *fakeModelAPI) Find(id interface{}, param model.QueryParam) (maps.MapStr, error) {
	if f.findErr != nil {
		return nil, f.findErr
	}
	if len(f.rows) == 0 {
		return nil, errors.New("not found")
	}
	return f.rows[0], nil
}
func (f *fakeModelAPI) Get(param model.QueryParam) ([]maps.MapStr, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.rows, nil
}
func (f *fakeModelAPI) Insert(columns []string, rows [][]interface{}) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	f.insert = columns
	return nil
}
func (f *fakeModelAPI) Update(id interface{}, row maps.MapStrAny) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	f.update = row
	return nil
}

func TestModelStoreOperations(t *testing.T) {
	now := time.Now().UTC()
	api := &fakeModelAPI{rows: []maps.MapStr{{
		"id": "shr_1", "resource_type": "workspace_file", "resource_id": "ws_1",
		"resource_ref": "main:a.txt", "provider_type": "workspace_file", "provider_ref": "ref",
		"otp_code": "code", "created_by": "user_1", "idempotency_key": "k",
		"request_hash": "h", "expires_at": now.Format(time.RFC3339),
		"status": StatusActive, "metadata": `{"filename":"a.txt"}`,
		"created_at": now.Format(time.RFC3339), "updated_at": now.Format(time.RFC3339),
	}}}
	store := &modelStore{model: api}
	ctx := context.Background()
	item := &Share{ID: "shr_1", ResourceType: "workspace_file", ResourceID: "ws_1", ExpiresAt: now, Status: StatusCreating}
	if err := store.Create(ctx, item); err != nil || len(api.insert) == 0 {
		t.Fatalf("create err=%v columns=%v", err, api.insert)
	}
	got, err := store.Get(ctx, "shr_1")
	if err != nil || got.ID != "shr_1" || got.Metadata["filename"] != "a.txt" {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	if _, err := store.GetByIdempotency(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, "shr_1", map[string]any{"status": StatusActive}); err != nil || api.update == nil {
		t.Fatalf("update err=%v update=%v", err, api.update)
	}
	api.rows[0]["expires_at"] = now.Add(-time.Hour).Format(time.RFC3339)
	if items, err := store.ListInactiveBefore(ctx, now, 10); err != nil || len(items) != 1 {
		t.Fatalf("inactive=%+v err=%v", items, err)
	}
	api.rows[0]["status"] = StatusRevoked
	api.rows[0]["expires_at"] = now.Add(time.Hour).Format(time.RFC3339)
	api.rows[0]["provider_ref"] = "ref"
	if items, err := store.ListInactiveBefore(ctx, now, 10); err != nil || len(items) != 1 {
		t.Fatalf("revoked cleanup=%+v err=%v", items, err)
	}
	api.rows[0]["provider_ref"] = ""
	if items, _ := store.ListInactiveBefore(ctx, now, 10); len(items) != 0 {
		t.Fatalf("revoked empty provider should be skipped: %+v", items)
	}
}

func TestModelStoreErrorBranches(t *testing.T) {
	ctx := context.Background()
	api := &fakeModelAPI{findErr: errors.New("find"), getErr: errors.New("get"), insertErr: errors.New("insert"), updateErr: errors.New("update")}
	store := &modelStore{model: api}
	if err := store.Create(ctx, &Share{ID: "x"}); err == nil {
		t.Fatal("create error expected")
	}
	if _, err := store.Get(ctx, "x"); err == nil {
		t.Fatal("get error expected")
	}
	if _, err := store.GetByIdempotency(ctx, "x"); err == nil {
		t.Fatal("idempotency error expected")
	}
	if err := store.Update(ctx, "x", map[string]any{"status": StatusActive}); err == nil {
		t.Fatal("update error expected")
	}
	if _, err := store.ListInactiveBefore(ctx, time.Now(), 1); err == nil {
		t.Fatal("list error expected")
	}
	// Empty update/list shortcut.
	if err := (&modelStore{model: api}).Update(ctx, "x", nil); err != nil {
		t.Fatal(err)
	}
}

func TestShareFromRowHelpers(t *testing.T) {
	row := map[string]interface{}{"id": 1, "expires_at": "bad", "metadata": "{"}
	item := shareFromRow(row)
	if item.ID != "1" || !item.ExpiresAt.IsZero() || item.Metadata != nil {
		t.Fatalf("item=%+v", item)
	}
	if nullableString("") != nil || nullableString("x") != "x" {
		t.Fatal("nullableString")
	}
	if stringValue(map[string]interface{}{"x": nil}, "x") != "" || stringValue(map[string]interface{}{"x": 2}, "x") != "2" {
		t.Fatal("stringValue")
	}
	if timeValue(int(1)).IsZero() != true {
		t.Fatal("timeValue")
	}
}

func TestNewServiceAndCloneMetadata(t *testing.T) {
	_ = NewService()
	if cloneMetadata(nil) != nil {
		t.Fatal("nil metadata")
	}
	input := map[string]any{"a": 1}
	out := cloneMetadata(input)
	out["a"] = 2
	if input["a"] != 1 {
		t.Fatal("metadata should be cloned")
	}
}

func TestShareFromRowMaps(t *testing.T) {
	now := time.Now().UTC()
	item := shareFromRow(map[string]interface{}{
		"id": "x", "created_at": now, "updated_at": now,
		"metadata": map[string]interface{}{"filename": "x"}, "__i18n": "",
	})
	if item.ID != "x" || item.Metadata["filename"] != "x" || !item.CreatedAt.Equal(now) {
		t.Fatalf("item=%+v", item)
	}
}

func TestModelStoreEmptyIdempotency(t *testing.T) {
	store := &modelStore{model: &fakeModelAPI{rows: nil}}
	if _, err := store.GetByIdempotency(context.Background(), "missing"); err == nil {
		t.Fatal("expected not found")
	}
}
