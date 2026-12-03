package workspaces

import (
	"testing"

	"github.com/yaoapp/yao/modules/grant"
)

func TestDefaultShareAndRole(t *testing.T) {
	cases := []struct {
		permissions []string
		share       bool
		role        string
	}{
		{[]string{"read"}, false, roleViewer},
		{[]string{"read", "write"}, true, roleEditor},
		{[]string{"read", "manage"}, true, roleAdmin},
		{[]string{"read", "use"}, false, roleViewer},
		{[]string{grant.PermissionShare}, true, ""},
	}
	for _, tc := range cases {
		permissions := addDefaultShare(tc.permissions)
		found := false
		for _, item := range permissions {
			if item == grant.PermissionShare {
				found = true
			}
		}
		if found != tc.share || roleFor(permissions) != tc.role {
			t.Fatalf("permissions=%v result=%v role=%s", tc.permissions, permissions, roleFor(permissions))
		}
	}
}

func TestWorkspaceShareRef(t *testing.T) {
	branch, path, err := parseWorkspaceShareRef("feature:reports/a.md")
	if err != nil || branch != "feature" || path != "reports/a.md" {
		t.Fatalf("branch=%s path=%s err=%v", branch, path, err)
	}
	if _, _, err := parseWorkspaceShareRef("main:../secret"); err == nil {
		t.Fatal("expected traversal error")
	}
}
