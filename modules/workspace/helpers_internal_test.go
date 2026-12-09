package workspace

import (
	"context"
	"testing"

	wstypes "github.com/yaoapp/yao/modules/workspace/types"
)

func TestOwnerKeyAndMetadataHelpers(t *testing.T) {
	if ownerKey(wstypes.ScopeUser, "u1", "t1") != "user:u1" {
		t.Fatal("user owner key")
	}
	if ownerKey(wstypes.ScopeTeam, "u1", "t1") != "team:t1" {
		t.Fatal("team owner key")
	}
	internal := internalMetadata(map[string]any{"public": "x", "_private": "y"}, map[string]any{"_state": "creating"})
	if internal["public"] != "x" || internal["_private"] != nil || internal["_state"] != "creating" {
		t.Fatalf("internal=%+v", internal)
	}
	external := externalMetadata(map[string]any{"public": "x", "_private": "y"}, map[string]any{"_state": "created"})
	if external["public"] != "x" || external["_private"] != nil || external["_state"] != "created" {
		t.Fatalf("external=%+v", external)
	}
	merged := mergePublicMetadata(map[string]any{"a": 1, "_x": 2}, map[string]any{"b": 3, "_y": 4})
	if len(merged) != 2 || merged["a"] != 1 || merged["b"] != 3 {
		t.Fatalf("merged=%+v", merged)
	}
}

func TestValidateCreate(t *testing.T) {
	cases := []wstypes.CreateRequest{
		{Name: "", ComputerID: "cmp"},
		{Name: "x"},
		{Name: "x", ComputerID: "cmp", Scope: "bad"},
		{Name: "x", ComputerID: "cmp", Scope: wstypes.ScopeTeam},
		{Name: "x", ComputerID: "cmp", Visibility: "bad"},
		{Name: string(make([]byte, 129)), ComputerID: "cmp"},
	}
	for _, item := range cases {
		if err := validateCreate(item); err == nil {
			t.Fatalf("expected invalid for %+v", item)
		}
	}
	if err := validateCreate(wstypes.CreateRequest{Name: "x", ComputerID: "cmp", Scope: wstypes.ScopeUser, Visibility: wstypes.VisibilityPrivate}); err != nil {
		t.Fatalf("valid: %v", err)
	}
}

func TestStoreValueHelpers(t *testing.T) {
	row := map[string]interface{}{
		"string": "value", "int": 3, "int64": int64(4), "float": float64(5),
		"bool": true, "bool_int": 1, "bool_string": "true",
	}
	if stringValue(row, "string") != "value" || stringValue(row, "missing") != "" {
		t.Fatal("stringValue")
	}
	if intValue(row, "int") != 3 || intValue(row, "int64") != 4 || intValue(row, "float") != 5 {
		t.Fatal("intValue")
	}
	if !boolValue(row, "bool") || !boolValue(row, "bool_int") || !boolValue(row, "bool_string") {
		t.Fatal("boolValue")
	}
	if timeValue("not-a-time").IsZero() == false {
		t.Fatal("timeValue should be zero")
	}
}

func TestStoreOrErrHelperBranches(t *testing.T) {
	s := &Service{}
	if err := s.storeOrErrUpdate(context.Background(), "id", map[string]interface{}{"x": 1}); err == nil {
		t.Fatal("expected update store error")
	}
	if _, err := s.storeOrErrGet(context.Background(), "id"); err == nil {
		t.Fatal("expected get store error")
	}
	s.failProvision(context.Background(), "id", "error")
	if _, err := s.OpenSystem(context.Background(), "id", OpenOptions{}); err == nil {
		t.Fatal("expected open system store error")
	}
	if got := s.nodeID(context.Background(), &wstypes.Workspace{ComputerID: "missing"}); got != "" {
		t.Fatalf("nodeID=%q", got)
	}
}
