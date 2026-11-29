package grant

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRowHelpers(t *testing.T) {
	cases := []struct {
		name string
		raw  Grant
	}{
		{"full", Grant{ID: "a", ResourceType: ResourceComputer, ResourceID: "r", SubjectType: SubjectUser, SubjectID: "u", Permissions: []string{"use"}, Status: StatusActive}},
		{"empty", Grant{}},
	}
	for _, tc := range cases {
		row := map[string]interface{}{
			"id": tc.raw.ID, "resource_type": tc.raw.ResourceType, "resource_id": tc.raw.ResourceID,
			"subject_type": tc.raw.SubjectType, "subject_id": tc.raw.SubjectID, "status": tc.raw.Status,
			"permissions": tc.raw.Permissions, "metadata": map[string]interface{}{"x": 1},
			"created_at": time.Now(), "updated_at": time.Now(),
		}
		got := grantFromRow(row)
		if got.ResourceType != tc.raw.ResourceType {
			t.Fatalf("%s: %+v", tc.name, got)
		}
	}
	if stringValue(map[string]interface{}{"x": 1}, "x") != "1" || stringValue(nil, "x") != "" {
		t.Fatal("string value")
	}
	if got := stringSliceValue([]string{"a"}); len(got) != 1 {
		t.Fatalf("slice: %v", got)
	}
	if got := stringSliceValue([]any{"a", nil}); len(got) != 1 {
		t.Fatalf("any slice: %v", got)
	}
	if got := stringSliceValue(`["a","b"]`); len(got) != 2 {
		t.Fatalf("json slice: %v", got)
	}
	if got := stringSliceValue("{bad}"); len(got) != 0 {
		t.Fatalf("bad slice: %v", got)
	}
	if got := mapValue(map[string]any{"a": 1}); got["a"].(int) != 1 {
		t.Fatalf("map: %v", got)
	}
	if got := mapValue(`{"a":1}`); got["a"].(float64) != 1 {
		t.Fatalf("json map: %v", got)
	}
	if mapValue(123) == nil {
		t.Fatal("bad map")
	}
	if got := timeValue(time.Now()); got == nil {
		t.Fatal("time value")
	}
	if got := timeValue("2026-01-02 03:04:05"); got == nil {
		t.Fatal("sql time")
	}
	if got := timeValue("2026-01-02T03:04:05Z"); got == nil {
		t.Fatal("rfc time")
	}
	if timeValue(42) != nil {
		t.Fatal("bad time")
	}
	if timeValueDefault(nil).IsZero() == false {
		t.Fatal("default time")
	}
}

func TestGrantHelpers(t *testing.T) {
	if !validResourceType(ResourceComputer) || validResourceType("bad") {
		t.Fatal("resource type")
	}
	now := time.Now().UTC()
	active := Grant{Status: StatusActive, SubjectType: SubjectUser, SubjectID: "u", ExpiresAt: nil}
	if !grantMatches(active, Subject{UserID: "u"}, now) || !grantMatches(Grant{Status: StatusActive, SubjectType: SubjectTeam, SubjectID: "t"}, Subject{TeamID: "t"}, now) {
		t.Fatal("grant match")
	}
	if grantMatches(active, Subject{TeamID: "t"}, now) || grantMatches(Grant{Status: StatusRevoked, SubjectType: SubjectUser, SubjectID: "u"}, Subject{UserID: "u"}, now) {
		t.Fatal("grant mismatch")
	}
	if grantMatches(Grant{Status: StatusActive, SubjectType: SubjectUser, SubjectID: "u", ExpiresAt: &now}, Subject{UserID: "u"}, now) {
		t.Fatal("expired match")
	}
	if grantMatches(Grant{Status: StatusActive, SubjectType: "role", SubjectID: "u"}, Subject{UserID: "u"}, now) {
		t.Fatal("role match")
	}
	decision := applyGrants(Decision{}, []Grant{{Permissions: []string{"read"}}, {Permissions: []string{"write"}}, {ExpiresAt: &now}}, []string{"read", "write"})
	if !decision.Allowed || len(decision.Permissions) != 2 || decision.ExpiresAt == nil {
		t.Fatalf("apply: %+v", decision)
	}
	if dec := applyGrants(Decision{}, []Grant{{Permissions: []string{"read"}}}, []string{"write"}); dec.Allowed || len(dec.Missing) != 1 {
		t.Fatalf("missing: %+v", dec)
	}
	if dec := applyGrants(Decision{}, nil, nil); dec.Allowed {
		t.Fatalf("empty: %+v", dec)
	}
	if err := validateAccessRequest(AccessRequest{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("validate: %v", err)
	}
	if err := validateAccessRequest(AccessRequest{Subject: Subject{UserID: "u"}, Resource: Resource{Type: "bad", ID: "x"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("validate bad: %v", err)
	}
	input, err := normalizeGrantInput(GrantInput{ResourceType: ResourceComputer, ResourceID: "r", SubjectType: SubjectUser, SubjectID: "u", Permissions: []string{" use ", "use"}})
	if err != nil || len(input.Permissions) != 1 || input.Metadata == nil {
		t.Fatalf("normalize: %+v err=%v", input, err)
	}
	if _, err := normalizeGrantInput(GrantInput{ResourceType: "bad", ResourceID: "r", SubjectType: SubjectUser, SubjectID: "u", Permissions: []string{"use"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("normalize bad: %v", err)
	}
	original := Grant{Permissions: []string{"read"}, Metadata: map[string]any{"a": 1}}
	clone := cloneGrant(original)
	clone.Permissions[0] = "write"
	clone.Metadata["a"] = 2
	if original.Permissions[0] != "read" || original.Metadata["a"].(int) != 1 {
		t.Fatal("clone must deep copy")
	}
	if got := cloneMetadata(nil); got == nil {
		t.Fatal("clone metadata")
	}
	if got := activeKey("a", "b", "c", "d"); len(got) != 64 {
		t.Fatalf("key: %s", got)
	}
	if !isUniqueError(errors.New("UNIQUE constraint")) || !isUniqueError(errors.New("duplicate key")) || isUniqueError(errors.New("other")) || isUniqueError(nil) {
		t.Fatal("unique error")
	}
	grantID := NewGrantID()
	if len(grantID) != 32 || grantID[:4] != "agr_" {
		t.Fatalf("grant ID: %q", grantID)
	}
	if got := fallbackRandomHex(14, 1); len(got) != 28 {
		t.Fatalf("fallback ID length: %d", len(got))
	}
}

func TestNilServiceBranches(t *testing.T) {
	var service *Service
	if service.nowTime().IsZero() {
		t.Fatal("nil now")
	}
	if _, err := service.Authorize(context.Background(), AccessRequest{}); err == nil {
		t.Fatal("nil authorize")
	}
	if _, err := service.ListAccessibleIDs(context.Background(), Subject{UserID: "u"}, ResourceComputer, "use", 1); err == nil {
		t.Fatal("nil accessible")
	}
	if _, err := service.List(context.Background(), Filter{}); err == nil {
		t.Fatal("nil store list must fail")
	}
	if _, err := service.EnsureActive(context.Background(), GrantInput{}); err == nil {
		t.Fatal("nil ensure")
	}
	if err := service.Rollback(context.Background(), Change{Grant: &Grant{ID: "x"}}); err == nil {
		t.Fatal("nil rollback")
	}
	if _, err := service.Revoke(context.Background(), "x", "u", ""); err == nil {
		t.Fatal("nil revoke")
	}
	if _, err := service.ExpireDue(context.Background(), time.Now(), 1); err == nil {
		t.Fatal("nil expire")
	}
	if grantStoreOrNil() != nil {
		t.Fatal("unexpected model store in unit test")
	}
	if storeless := newWithStore(nil); storeless == nil {
		t.Fatal("newWithStore returned nil")
	} else if _, err := storeless.List(context.Background(), Filter{}); err == nil {
		t.Fatal("nil store list must fail")
	}
}

func TestGrantInternalMore(t *testing.T) {
	if got := stringSliceFromAny([]string{"a"}); len(got) != 1 {
		t.Fatalf("slice: %v", got)
	}
	if got := stringSliceFromAny([]any{"a", nil}); len(got) != 1 {
		t.Fatalf("any slice: %v", got)
	}
	if got := stringSliceFromAny(123); len(got) != 0 {
		t.Fatalf("bad slice: %v", got)
	}
	now := time.Now()
	original := Grant{ExpiresAt: &now, CreatedAt: now, UpdatedAt: now}
	clone := cloneGrant(original)
	if clone.ExpiresAt == nil || clone.ExpiresAt == original.ExpiresAt {
		t.Fatal("expiry clone")
	}
	if clone.CreatedAt != now {
		t.Fatal("time copy")
	}
}
