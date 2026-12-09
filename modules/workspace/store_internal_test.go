package workspace

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
	wstypes "github.com/yaoapp/yao/modules/workspace/types"
)

func TestWorkspaceFromRowVariants(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	row := map[string]interface{}{
		"id": "ws", "name": "n", "description": "d", "scope": "user", "visibility": "private",
		"computer_id": "cmp", "remote_id": "remote", "status": "active", "position": "3",
		"pinned": "1", "listed": 1, "__yao_created_by": "u", "__yao_team_id": "t",
		"metadata": `{"a":1}`, "created_at": now.Format(time.RFC3339), "updated_at": now,
	}
	item := workspaceFromRow(row)
	if item.ID != "ws" || item.Position != 3 || !item.Pinned || !item.Listed || item.Metadata["a"].(float64) != 1 {
		t.Fatalf("item=%+v", item)
	}
	row["metadata"] = nil
	item = workspaceFromRow(row)
	if item.Metadata != nil || item.CreatedAt.IsZero() || item.UpdatedAt.Equal(time.Time{}) {
		t.Fatalf("item=%+v", item)
	}
	row["metadata"] = 42
	row["created_at"] = "bad"
	row["updated_at"] = 42
	item = workspaceFromRow(row)
	if item.Metadata != nil || !item.CreatedAt.IsZero() || !item.UpdatedAt.IsZero() {
		t.Fatalf("item=%+v", item)
	}
}

func TestValueHelperBranches(t *testing.T) {
	row := map[string]interface{}{
		"int64": int64(7), "string_int": "8", "bad_int": "x",
		"bool_str_false": "false", "bool_int_zero": int64(0),
	}
	if intValue(row, "int64") != 7 || intValue(row, "string_int") != 8 || intValue(row, "bad_int") != 0 {
		t.Fatal("intValue")
	}
	if boolValue(row, "bool_str_false") || boolValue(row, "bool_int_zero") {
		t.Fatal("boolValue")
	}
	if !boolValue(map[string]interface{}{"x": int64(1)}, "x") {
		t.Fatal("bool int")
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		value := time.Now().UTC().Truncate(time.Second)
		if timeValue(value.Format(layout)).IsZero() {
			t.Fatalf("time layout %s", layout)
		}
	}
}

func TestValidateCreateBranches(t *testing.T) {
	cases := []wstypes.CreateRequest{
		{Name: "x", ComputerID: "cmp", Scope: wstypes.ScopeUser, Visibility: wstypes.VisibilityPrivate},
		{Name: "x", ComputerID: "cmp", Scope: wstypes.ScopeTeam, TeamID: "team", Visibility: wstypes.VisibilityShared},
	}
	for _, item := range cases {
		if err := validateCreate(item); err != nil {
			t.Fatalf("valid %+v: %v", item, err)
		}
	}
}

func TestModelStoreCanceledContext(t *testing.T) {
	store := &modelStore{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.List(ctx, wstypes.Filter{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("list err=%v", err)
	}
	if _, err := store.Get(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("get err=%v", err)
	}
	if _, err := store.GetByIdempotency(ctx, "key"); !errors.Is(err, context.Canceled) {
		t.Fatalf("idem err=%v", err)
	}
	if err := store.Create(ctx, &wstypes.Workspace{}, "", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("create err=%v", err)
	}
	if err := store.Update(ctx, "id", map[string]interface{}{"x": 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("update err=%v", err)
	}
	if err := store.Delete(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("delete err=%v", err)
	}
}

func TestHelperValueBranches(t *testing.T) {
	if stringValue(map[string]interface{}{"x": 3}, "x") != "3" {
		t.Fatal("stringValue int")
	}
	if boolValue(map[string]interface{}{"x": "0"}, "x") {
		t.Fatal("bool string false")
	}
	if intValue(map[string]interface{}{"x": "bad"}, "x") != 0 {
		t.Fatal("int invalid")
	}
}

type fakeModel struct {
	find       maps.MapStr
	findErr    error
	rows       []maps.MapStr
	getErr     error
	insertErr  error
	updateErr  error
	deleteErr  error
	lastGet    model.QueryParam
	lastInsert []string
	lastUpdate maps.MapStrAny
}

func (m *fakeModel) Find(id interface{}, param model.QueryParam) (maps.MapStr, error) {
	if m.findErr != nil {
		return nil, m.findErr
	}
	if m.find == nil {
		return nil, errors.New("not found")
	}
	return m.find, nil
}
func (m *fakeModel) Get(param model.QueryParam) ([]maps.MapStr, error) {
	m.lastGet = param
	return m.rows, m.getErr
}
func (m *fakeModel) Insert(columns []string, rows [][]interface{}) error {
	m.lastInsert = columns
	return m.insertErr
}
func (m *fakeModel) Update(id interface{}, row maps.MapStrAny) error {
	m.lastUpdate = row
	return m.updateErr
}
func (m *fakeModel) Delete(id interface{}) error { return m.deleteErr }

func TestModelStoreMethods(t *testing.T) {
	now := time.Now().UTC()
	row := maps.MapStr{
		"id": "ws", "name": "n", "scope": "user", "visibility": "private", "computer_id": "cmp",
		"status": "active", "listed": true, "created_at": now, "updated_at": now,
	}
	model := &fakeModel{find: row, rows: []maps.MapStr{row}}
	store := &modelStore{model: model}
	ctx := context.Background()
	items, err := store.List(ctx, wstypes.Filter{ComputerID: "cmp", Scope: "user", Status: "active", Listed: boolPtr(true), IDs: []string{"ws"}})
	if err != nil || len(items) != 1 || items[0].ID != "ws" || len(model.lastGet.Wheres) < 4 {
		t.Fatalf("list=%+v err=%v wheres=%+v", items, err, model.lastGet.Wheres)
	}
	if _, err := store.Get(ctx, "ws"); err != nil {
		t.Fatal(err)
	}
	model.findErr = errors.New("missing")
	if _, err := store.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing err=%v", err)
	}
	model.findErr = nil
	model.rows = []maps.MapStr{row}
	if item, err := store.GetByIdempotency(ctx, "key"); err != nil || item.ID != "ws" {
		t.Fatalf("idem=%+v err=%v", item, err)
	}
	model.rows = nil
	if _, err := store.GetByIdempotency(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("idem missing err=%v", err)
	}
	item := &wstypes.Workspace{ID: "ws", Name: "n", ComputerID: "cmp", Status: "active", Metadata: map[string]any{"a": 1}}
	if err := store.Create(ctx, item, "key", "hash"); err != nil || !containsValue(model.lastInsert, "idempotency_key") {
		t.Fatalf("create err=%v columns=%v", err, model.lastInsert)
	}
	if err := store.Create(ctx, &wstypes.Workspace{ID: "ws2"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, "ws", map[string]interface{}{"name": "x"}); err != nil || model.lastUpdate["name"] != "x" {
		t.Fatalf("update err=%v row=%v", err, model.lastUpdate)
	}
	if err := store.Update(ctx, "ws", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, "ws"); err != nil {
		t.Fatal(err)
	}
	model.insertErr = errors.New("insert")
	if err := store.Create(ctx, item, "", ""); err == nil {
		t.Fatal("expected insert error")
	}
	model.updateErr = errors.New("update")
	if err := store.Update(ctx, "ws", map[string]interface{}{"x": 1}); err == nil {
		t.Fatal("expected update error")
	}
	model.deleteErr = errors.New("delete")
	if err := store.Delete(ctx, "ws"); err == nil {
		t.Fatal("expected delete error")
	}
}

func boolPtr(value bool) *bool { return &value }

func containsValue(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func TestWorkspacePublicSanitizesMetadata(t *testing.T) {
	item := wstypes.Workspace{ID: "ws", RemoteID: "remote", Metadata: map[string]any{"public": 1, "_state": 2}}
	public := item.Public()
	if public.RemoteID != "" || public.Metadata["public"] != 1 || public.Metadata["_state"] != nil {
		t.Fatalf("public=%+v", public)
	}
	page := wstypes.Page{Data: []wstypes.Workspace{item}}.Public()
	if len(page.Data) != 1 || page.Data[0].Metadata["_state"] != nil {
		t.Fatalf("page=%+v", page)
	}
}

func TestWorkspaceFromRowI18n(t *testing.T) {
	item := workspaceFromRow(map[string]interface{}{
		"id": "ws_i18n", "name": "fallback", "status": wstypes.StatusActive,
		"__i18n": map[string]interface{}{
			"zh-CN": map[string]interface{}{"name": "中文", "description": "描述", "ignored": "x"},
			"empty": map[string]interface{}{"name": ""},
		},
	})
	if item.ID != "ws_i18n" || item.I18n["zh-CN"].Name != "中文" || item.I18n["zh-CN"].Description != "描述" {
		t.Fatalf("workspace=%+v", item)
	}
	if _, ok := item.I18n["empty"]; ok {
		t.Fatalf("empty locale should be dropped: %+v", item.I18n)
	}
}
