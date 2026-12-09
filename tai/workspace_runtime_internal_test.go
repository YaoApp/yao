package tai

import (
	"errors"
	"testing"

	taiworkspace "github.com/yaoapp/tai-golang/workspace"
	workspace "github.com/yaoapp/yao/modules/workspace"
)

func TestClassifyWorkspaceError(t *testing.T) {
	if err := classifyWorkspaceError(&taiworkspace.ErrorResponse{Code: "NOT_FOUND", Message: "gone"}); !errors.Is(err, workspace.ErrRuntimeMissing) {
		t.Fatalf("not found: %v", err)
	}
	other := errors.New("other")
	if err := classifyWorkspaceError(other); err != other {
		t.Fatalf("other: %v", err)
	}
}
