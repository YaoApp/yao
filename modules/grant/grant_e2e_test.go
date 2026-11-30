//go:build e2e

package grant_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/yao/e2e/env"
	"github.com/yaoapp/yao/modules/grant"
	commontypes "github.com/yaoapp/yao/modules/types"
)

var (
	sharedEnv *env.Environment
	sharedErr error
)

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

func TestE2EGrantAuthorizeAndBatch(t *testing.T) {
	_ = testEnvironment(t)
	service := grant.New()
	ctx := context.Background()
	resourceID := "cmp_e2e_" + unique()
	userID := "user_e2e_" + unique()
	teamID := "team_e2e_" + unique()

	userChange, err := service.EnsureActive(ctx, grant.GrantInput{
		ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectUser, SubjectID: userID,
		Permissions: []string{grant.PermissionUse}, ApprovalRequestID: "apr_" + unique(),
	})
	if err != nil || !userChange.Created || userChange.Grant == nil {
		t.Fatalf("create user grant: %+v err=%v", userChange, err)
	}
	if _, err := service.EnsureActive(ctx, grant.GrantInput{
		ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectTeam, SubjectID: teamID,
		Permissions: []string{grant.PermissionUse}, ApprovalRequestID: "apr_" + unique(),
	}); err != nil {
		t.Fatalf("create team grant: %v", err)
	}
	decision, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: userID, TeamID: teamID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}, Permissions: []string{grant.PermissionUse}})
	if err != nil || !decision.Allowed || len(decision.Sources) != 2 {
		t.Fatalf("authorize: %+v err=%v", decision, err)
	}
	missing, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: userID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}, Permissions: []string{"admin"}})
	if err != nil || missing.Allowed || len(missing.Missing) != 1 {
		t.Fatalf("missing permission: %+v err=%v", missing, err)
	}
	denied, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: "user_other"}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}, Permissions: []string{grant.PermissionUse}})
	if err != nil || denied.Allowed {
		t.Fatalf("denied: %+v err=%v", denied, err)
	}
	if _, err := service.Authorize(ctx, grant.AccessRequest{Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}}); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("empty subject err=%v want invalid", err)
	}
	otherID := "cmp_other_" + unique()
	if _, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: otherID, SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{grant.PermissionUse}}); err != nil {
		t.Fatalf("create other grant: %v", err)
	}
	many, err := service.AuthorizeMany(ctx, grant.Subject{UserID: userID, TeamID: teamID}, grant.ResourceComputer, []string{resourceID, otherID, "cmp_missing"}, grant.PermissionUse)
	if err != nil || !many[resourceID].Allowed || !many[otherID].Allowed || many["cmp_missing"].Allowed {
		t.Fatalf("authorize many: %+v err=%v", many, err)
	}
	ids, err := service.ListAccessibleIDs(ctx, grant.Subject{UserID: userID, TeamID: teamID}, grant.ResourceComputer, grant.PermissionUse, 10)
	if err != nil || len(ids) < 2 {
		t.Fatalf("accessible ids: %v err=%v", ids, err)
	}
	page, err := service.List(ctx, grant.Filter{ResourceType: grant.ResourceComputer, Permission: grant.PermissionUse, Pagination: typesPagination(1, 1)})
	if err != nil || page.Total < 1 || len(page.Data) != 1 {
		t.Fatalf("list grants: %+v err=%v", page, err)
	}
}

func TestE2EGrantEnsureMergeRollbackRevokeExpiry(t *testing.T) {
	_ = testEnvironment(t)
	service := grant.New()
	ctx := context.Background()
	resourceID := "cmp_merge_" + unique()
	userID := "user_merge_" + unique()
	firstApproval := "apr_first_" + unique()
	first, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"read"}, ApprovalRequestID: firstApproval})
	if err != nil || !first.Created {
		t.Fatalf("first grant: %+v err=%v", first, err)
	}
	secondApproval := "apr_second_" + unique()
	second, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"write"}, ApprovalRequestID: secondApproval})
	if err != nil || second.Created || second.Previous == nil || len(second.Grant.Permissions) != 2 {
		t.Fatalf("merge grant: %+v err=%v", second, err)
	}
	approvals := testStrings(second.Grant.Metadata["approvals"])
	if len(approvals) < 2 {
		t.Fatalf("grant provenance history missing: %+v", second.Grant.Metadata)
	}
	if err := service.Rollback(ctx, second); err != nil {
		t.Fatalf("rollback merge: %v", err)
	}
	restored, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: userID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}, Permissions: []string{"read"}})
	if err != nil || !restored.Allowed {
		t.Fatalf("restored grant: %+v err=%v", restored, err)
	}
	write, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: userID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}, Permissions: []string{"write"}})
	if err != nil || write.Allowed {
		t.Fatalf("write should be rolled back: %+v err=%v", write, err)
	}
	createdApproval := "apr_created_" + unique()
	created, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: "cmp_created_" + unique(), SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"use"}, ApprovalRequestID: createdApproval})
	if err != nil {
		t.Fatalf("created grant: %v", err)
	}
	if err := service.Rollback(ctx, created); err != nil {
		t.Fatalf("rollback created: %v", err)
	}
	revoked, err := service.Revoke(ctx, first.Grant.ID, "admin", "test")
	if err != nil || revoked.Status != grant.StatusRevoked {
		t.Fatalf("revoke: %+v err=%v", revoked, err)
	}
	if _, err := service.Revoke(ctx, "missing_"+unique(), "admin", "test"); !errors.Is(err, grant.ErrNotFound) {
		t.Fatalf("revoke missing err=%v want not found", err)
	}
	expiringID := "cmp_expire_" + unique()
	expiredAt := time.Now().UTC().Add(-time.Minute)
	if _, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: expiringID, SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"use"}, ExpiresAt: &expiredAt}); err != nil {
		t.Fatalf("expiring grant: %v", err)
	}
	decision, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: userID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: expiringID}, Permissions: []string{"use"}})
	if err != nil || decision.Allowed {
		t.Fatalf("expired authorize: %+v err=%v", decision, err)
	}
	if _, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: "invalid", ResourceID: "x", SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"use"}}); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("invalid resource err=%v", err)
	}
}

func unique() string { return time.Now().Format("150405.000000000") }

func typesPagination(page, size int) commontypes.Pagination {
	return commontypes.Pagination{Page: page, PageSize: size}
}

func TestE2EGrantBranches(t *testing.T) {
	_ = testEnvironment(t)
	service := grant.New()
	ctx := context.Background()
	resourceID := "cmp_branch_" + unique()
	userID := "user_branch_" + unique()

	// EnsureActive validation branches.
	if _, err := service.EnsureActive(ctx, grant.GrantInput{}); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("empty input err=%v", err)
	}
	if _, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: "x", SubjectType: "role", SubjectID: "r", Permissions: []string{"use"}}); !errors.Is(err, grant.ErrUnsupported) {
		t.Fatalf("role subject err=%v", err)
	}
	if _, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: "x", SubjectType: grant.SubjectUser, SubjectID: userID}); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("empty permission err=%v", err)
	}
	if _, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: "x", SubjectType: grant.SubjectUser, SubjectID: "", Permissions: []string{"use"}}); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("empty subject err=%v", err)
	}
	if _, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: "", SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"use"}}); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("empty resource err=%v", err)
	}

	created, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"use"}, ApprovalRequestID: "apr_x"})
	if err != nil {
		t.Fatalf("created: %v", err)
	}
	if decision, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: userID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}}); err != nil || !decision.Allowed {
		t.Fatalf("empty permissions: %+v err=%v", decision, err)
	}
	if decision, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{TeamID: "other"}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}, Permissions: []string{"use"}}); err != nil || decision.Allowed {
		t.Fatalf("team deny: %+v err=%v", decision, err)
	}
	if _, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: userID}, Resource: grant.Resource{Type: "bad", ID: resourceID}}); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("bad resource err=%v", err)
	}
	if ids, err := service.ListAccessibleIDs(ctx, grant.Subject{UserID: userID}, grant.ResourceComputer, "missing", 10); err != nil || len(ids) != 0 {
		t.Fatalf("permission filter ids=%v err=%v", ids, err)
	}
	if ids, err := service.ListAccessibleIDs(ctx, grant.Subject{UserID: userID}, grant.ResourceComputer, grant.PermissionUse, 1); err != nil || len(ids) != 1 {
		t.Fatalf("limit ids=%v err=%v", ids, err)
	}
	if _, err := service.ListAccessibleIDs(ctx, grant.Subject{UserID: userID}, "bad", "", 1); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("bad accessible resource err=%v", err)
	}
	if many, err := service.AuthorizeMany(ctx, grant.Subject{UserID: userID}, "bad", []string{"x"}); !errors.Is(err, grant.ErrInvalid) || len(many) != 0 {
		t.Fatalf("bad many err=%v many=%v", err, many)
	}
	if many, err := service.AuthorizeMany(ctx, grant.Subject{UserID: userID}, grant.ResourceComputer, nil); err != nil || len(many) != 0 {
		t.Fatalf("empty many err=%v many=%v", err, many)
	}
	page, err := service.List(ctx, grant.Filter{ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectUser, SubjectID: userID, Status: grant.StatusActive, Permission: "missing", Pagination: typesPagination(1, 10)})
	if err != nil || page.Total != 0 {
		t.Fatalf("permission list: %+v err=%v", page, err)
	}
	page, err = service.List(ctx, grant.Filter{ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectUser, SubjectID: userID, Status: grant.StatusActive, Pagination: typesPagination(2, 10)})
	if err != nil || page.Total != 1 || len(page.Data) != 0 {
		t.Fatalf("offset list: %+v err=%v", page, err)
	}
	if _, err := service.Revoke(ctx, "", "admin", "x"); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("revoke empty err=%v", err)
	}
	if err := service.Rollback(ctx, grant.Change{}); !errors.Is(err, grant.ErrRollback) {
		t.Fatalf("rollback empty err=%v", err)
	}
	if err := service.Rollback(ctx, grant.Change{Grant: &grant.Grant{ID: "missing", ApprovalRequestID: "apr_x"}}); !errors.Is(err, grant.ErrRollback) {
		t.Fatalf("rollback missing err=%v want ErrRollback", err)
	}
	if _, err := service.Revoke(ctx, created.Grant.ID, "admin", "branch"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	// Expired existing row must be expired and re-created.
	expiredAt := time.Now().UTC().Add(-time.Minute)
	expired, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: "cmp_expired_" + unique(), SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"use"}, ExpiresAt: &expiredAt})
	if err != nil {
		t.Fatalf("expired create: %v", err)
	}
	fresh, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: expired.Grant.ResourceID, SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"read"}})
	if err != nil || !fresh.Created {
		t.Fatalf("expired recreate: %+v err=%v", fresh, err)
	}
	dueID := "cmp_due_" + unique()
	past := time.Now().UTC().Add(-time.Minute)
	if _, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: dueID, SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"use"}, ExpiresAt: &past}); err != nil {
		t.Fatalf("create due grant: %v", err)
	}
	if n, err := service.ExpireDue(ctx, time.Now().UTC(), 100); err != nil || n < 1 {
		t.Fatalf("expire due n=%d err=%v", n, err)
	}
}

func testStrings(value interface{}) []string {
	switch v := value.(type) {
	case []string:
		return v
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, fmt.Sprint(item))
		}
		return out
	}
	return nil
}

func TestE2EGrantNormalizeLegacyActiveKeys(t *testing.T) {
	_ = testEnvironment(t)
	service := grant.New()
	ctx := context.Background()
	resourceID := "cmp_legacy_" + unique()
	userID := "user_legacy_" + unique()
	m := model.Select("__yao.access_grants")
	if m == nil {
		t.Fatal("access_grants model not loaded")
	}
	ids := []string{"agr_legacy_a_" + unique(), "agr_legacy_b_" + unique()}
	columns := []string{"id", "resource_type", "resource_id", "subject_type", "subject_id", "permissions", "status", "metadata"}
	values := [][]interface{}{
		{ids[0], grant.ResourceComputer, resourceID, grant.SubjectUser, userID, []string{grant.PermissionUse}, grant.StatusActive, map[string]any{"legacy": true}},
		{ids[1], grant.ResourceComputer, resourceID, grant.SubjectUser, userID, []string{grant.PermissionUse}, grant.StatusActive, map[string]any{"legacy": true}},
	}
	if err := m.Insert(columns, values); err != nil {
		t.Fatalf("insert legacy grants: %v", err)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_ = m.Delete(id)
		}
	})
	changed, err := service.NormalizeActiveKeys(ctx, 100)
	if err != nil || changed < 2 {
		t.Fatalf("normalize changed=%d err=%v", changed, err)
	}
	page, err := service.List(ctx, grant.Filter{ResourceType: grant.ResourceComputer, ResourceID: resourceID, Status: grant.StatusActive, Pagination: typesPagination(1, 10)})
	if err != nil || page.Total != 1 {
		t.Fatalf("normalized active grants: %+v err=%v", page, err)
	}
	decision, err := service.Authorize(ctx, grant.AccessRequest{Subject: grant.Subject{UserID: userID}, Resource: grant.Resource{Type: grant.ResourceComputer, ID: resourceID}, Permissions: []string{grant.PermissionUse}})
	if err != nil || !decision.Allowed {
		t.Fatalf("normalized authorization: %+v err=%v", decision, err)
	}
	again, err := service.NormalizeActiveKeys(ctx, 100)
	if err != nil || again != 0 {
		t.Fatalf("idempotent normalize changed=%d err=%v", again, err)
	}
}

func TestE2EGrantNormalizePreservesExistingActiveKey(t *testing.T) {
	_ = testEnvironment(t)
	service := grant.New()
	ctx := context.Background()
	resourceID := "cmp_normkey_" + unique()
	userID := "user_normkey_" + unique()
	first, err := service.EnsureActive(ctx, grant.GrantInput{ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectUser, SubjectID: userID, Permissions: []string{"use"}})
	if err != nil {
		t.Fatalf("ensure active: %v", err)
	}
	m := model.Select("__yao.access_grants")
	legacyID := "agr_normlegacy_" + unique()
	if err := m.Insert([]string{"id", "resource_type", "resource_id", "subject_type", "subject_id", "permissions", "status"}, [][]interface{}{{legacyID, grant.ResourceComputer, resourceID, grant.SubjectUser, userID, []string{"use"}, grant.StatusActive}}); err != nil {
		t.Fatalf("insert legacy duplicate: %v", err)
	}
	t.Cleanup(func() { _ = m.Delete(legacyID) })
	changed, err := service.NormalizeActiveKeys(ctx, 100)
	if err != nil || changed < 1 {
		t.Fatalf("normalize changed=%d err=%v", changed, err)
	}
	page, err := service.List(ctx, grant.Filter{ResourceType: grant.ResourceComputer, ResourceID: resourceID, Status: grant.StatusActive, Pagination: typesPagination(1, 10)})
	if err != nil || page.Total != 1 || len(page.Data) != 1 || page.Data[0].ID != first.Grant.ID {
		t.Fatalf("preserved key list: %+v err=%v", page, err)
	}
}

func TestE2ERevokeResource(t *testing.T) {
	_ = testEnvironment(t)
	service := grant.New()
	ctx := context.Background()
	resourceID := "cmp_revoke_resource_" + unique()
	otherResourceID := "cmp_revoke_other_" + unique()

	for _, input := range []grant.GrantInput{
		{ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectUser, SubjectID: "user_" + unique(), Permissions: []string{grant.PermissionUse}},
		{ResourceType: grant.ResourceComputer, ResourceID: resourceID, SubjectType: grant.SubjectTeam, SubjectID: "team_" + unique(), Permissions: []string{grant.PermissionUse}},
		{ResourceType: grant.ResourceComputer, ResourceID: otherResourceID, SubjectType: grant.SubjectUser, SubjectID: "user_other_" + unique(), Permissions: []string{grant.PermissionUse}},
	} {
		if _, err := service.EnsureActive(ctx, input); err != nil {
			t.Fatalf("create grant: %v", err)
		}
	}

	revoked, err := service.RevokeResource(ctx, grant.ResourceComputer, resourceID, "admin", "delete")
	if err != nil || revoked != 2 {
		t.Fatalf("revoked=%d err=%v", revoked, err)
	}
	active, err := service.List(ctx, grant.Filter{ResourceType: grant.ResourceComputer, ResourceID: resourceID, Status: grant.StatusActive, Pagination: typesPagination(1, 100)})
	if err != nil || active.Total != 0 {
		t.Fatalf("active grants after revoke=%+v err=%v", active, err)
	}
	other, err := service.List(ctx, grant.Filter{ResourceType: grant.ResourceComputer, ResourceID: otherResourceID, Status: grant.StatusActive, Pagination: typesPagination(1, 100)})
	if err != nil || other.Total != 1 {
		t.Fatalf("other resource grants=%+v err=%v", other, err)
	}

	none, err := service.RevokeResource(ctx, grant.ResourceComputer, resourceID, "admin", "delete again")
	if err != nil || none != 0 {
		t.Fatalf("idempotent revoke=%d err=%v", none, err)
	}
	if _, err := service.RevokeResource(ctx, "invalid", resourceID, "admin", "delete"); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("invalid resource err=%v", err)
	}
	if _, err := service.RevokeResource(ctx, grant.ResourceComputer, "", "admin", "delete"); !errors.Is(err, grant.ErrInvalid) {
		t.Fatalf("empty resource err=%v", err)
	}
}
