package sessions

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/modules/session"
)

func TestStreamHelpers(t *testing.T) {
	if status, ok := terminalTurnStatus(map[string]any{"state": "idle", "stopReason": "end_turn"}); !ok || status != session.TurnStatusCompleted {
		t.Fatalf("normal=%s ok=%v", status, ok)
	}
	if status, ok := terminalTurnStatus(map[string]any{"state": "idle", "stopReason": "cancelled"}); !ok || status != session.TurnStatusCancelled {
		t.Fatalf("cancel=%s ok=%v", status, ok)
	}
	if status, ok := terminalTurnStatus(map[string]any{"state": "idle", "stopReason": "error"}); !ok || status != session.TurnStatusFailed {
		t.Fatalf("error=%s ok=%v", status, ok)
	}
	if _, ok := terminalTurnStatus(map[string]any{"state": "requires_action"}); ok {
		t.Fatal("requires_action should not terminal")
	}
	msg := messageFromMap(map[string]any{"message": "hello", "attachments": []string{"a"}})
	if msg == nil || msg.Message != "hello" || len(msg.Attachments) != 1 {
		t.Fatalf("msg=%+v", msg)
	}
	if messageFromMap(map[string]any{}) != nil {
		t.Fatal("empty message should be nil")
	}
	if _, err := realtimeRequest(map[string]any{"model": "x"}); err != nil {
		t.Fatal(err)
	}
}

func TestHandlerHelpers(t *testing.T) {
	if page, size := normalize(0, 0); page != 1 || size != 20 {
		t.Fatalf("normalize=%d/%d", page, size)
	}
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("GET", "/?limit=3", nil)
	if queryInt(c, "limit") != 3 || queryInt(c, "missing") != 0 {
		t.Fatal("queryInt")
	}
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	writeError(c, session.ErrForbidden)
	if rec.Code != 403 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := json.Marshal(gin.H{"ok": true}); err != nil {
		t.Fatal(err)
	}
}
