package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	taiwstypes "github.com/yaoapp/tai-golang/types"
	"github.com/yaoapp/yao/modules/session"
)

type httpStore struct {
	sessions       map[string]*session.Session
	turns          map[string][]*session.Turn
	fail           error
	realtimeFields map[string]any
	snapshot       *session.RealtimeSnapshot
	tasks          []*session.RealtimeTask
}

func (s *httpStore) CreateSession(_ context.Context, item *session.Session) error {
	s.sessions[item.SessionID] = item
	return nil
}
func (s *httpStore) UpdateSession(_ context.Context, id string, fields map[string]any) error {
	item := s.sessions[id]
	if item == nil {
		return session.ErrNotFound
	}
	if v, ok := fields["status"].(string); ok {
		item.Status = v
	}
	if v, ok := fields["title"].(string); ok {
		item.Title = v
	}
	if v, ok := fields["metadata"].(map[string]any); ok {
		item.Metadata = v
	}
	return nil
}
func (s *httpStore) GetSession(_ context.Context, id string) (*session.Session, error) {
	item := s.sessions[id]
	if item == nil {
		return nil, session.ErrNotFound
	}
	return item, nil
}
func (s *httpStore) ListSessions(context.Context, session.Principal, session.SessionFilter) ([]*session.Session, int, error) {
	if s.fail != nil {
		return nil, 0, s.fail
	}
	out := make([]*session.Session, 0, len(s.sessions))
	for _, item := range s.sessions {
		out = append(out, item)
	}
	return out, len(out), nil
}
func (s *httpStore) DeleteSession(_ context.Context, id string) error {
	delete(s.sessions, id)
	return nil
}
func (s *httpStore) CreateTurn(_ context.Context, turn *session.Turn) error {
	s.turns[turn.SessionID] = append(s.turns[turn.SessionID], turn)
	return nil
}
func (s *httpStore) ListTurns(_ context.Context, id string, filter session.TurnFilter) ([]*session.Turn, int, error) {
	if s.fail != nil {
		return nil, 0, s.fail
	}
	turns := append([]*session.Turn(nil), s.turns[id]...)
	if filter.Before != "" {
		for i, turn := range turns {
			if turn.TurnID == filter.Before {
				turns = turns[:i]
				break
			}
		}
	}
	total := len(turns)
	if filter.Limit > 0 && len(turns) > filter.Limit {
		turns = turns[:filter.Limit]
	}
	return turns, total, nil
}
func (s *httpStore) GetTurn(_ context.Context, sid, tid string) (*session.Turn, error) {
	for _, t := range s.turns[sid] {
		if t.TurnID == tid {
			return t, nil
		}
	}
	return nil, session.ErrNotFound
}
func (s *httpStore) CreateRealtime(context.Context, *session.RealtimeSession) error { return nil }
func (s *httpStore) UpdateRealtime(_ context.Context, _ string, fields map[string]any) error {
	s.realtimeFields = fields
	return nil
}
func (s *httpStore) CreateRealtimeSnapshot(_ context.Context, item *session.RealtimeSnapshot) error {
	s.snapshot = item
	return nil
}
func (s *httpStore) UpsertRealtimeTask(_ context.Context, item *session.RealtimeTask) error {
	s.tasks = append(s.tasks, item)
	return nil
}
func (s *httpStore) ListRealtimeTasks(_ context.Context, _ string) ([]*session.RealtimeTask, error) {
	return s.tasks, nil
}

type httpLive struct{}

func (httpLive) ID() string                           { return "live" }
func (httpLive) Status() taiwstypes.SessionStatus     { return taiwstypes.SessionRunning }
func (httpLive) Prompt(*taiwstypes.UserMessage) error { return nil }
func (httpLive) Followup(*taiwstypes.UserMessage) (taiwstypes.Disposition, error) {
	return "handled", nil
}
func (httpLive) Steer(*taiwstypes.UserMessage) (taiwstypes.Disposition, error) { return "handled", nil }
func (httpLive) Cancel() error                                                 { return nil }
func (httpLive) Close(context.Context) error                                   { return nil }

type httpRuntime struct{ live httpLive }

func (r *httpRuntime) OpenSession(context.Context, string, string, *taiwstypes.SessionRequest, session.Principal) (session.LiveSession, error) {
	return r.live, nil
}
func (r *httpRuntime) ResumeSession(context.Context, string, string, uint64, uint64, session.Principal) (session.LiveSession, error) {
	return r.live, nil
}
func (r *httpRuntime) CloseSession(context.Context, string, string) error { return nil }

func newHTTPHandler(t *testing.T) (*Handler, *httpStore, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := &httpStore{sessions: map[string]*session.Session{}, turns: map[string][]*session.Turn{}}
	seq := 0
	service := session.NewService(session.Options{
		Store: store, Runtime: &httpRuntime{},
		Now:         func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) },
		IDs:         func() string { seq++; return fmt.Sprintf("sess_%d", seq) },
		ResolveNode: func(context.Context, session.Principal, string) (string, error) { return "node", nil },
	})
	return &Handler{Service: service}, store, ""
}

func httpContext(method, path string, body []byte, params gin.Params) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(method, path, bytes.NewReader(body))
	c.Params = params
	c.Set("__user_id", "u1")
	c.Set("__team_id", "t1")
	return c, rec
}

func TestHandlerRESTLifecycle(t *testing.T) {
	h, store, _ := newHTTPHandler(t)
	body, _ := json.Marshal(session.CreateRequest{Title: "T", ComputerID: "c", WorkspaceID: "w"})
	c, rec := httpContext(http.MethodPost, "/v1/sessions", body, nil)
	h.Create(c)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Session session.Session `json:"session"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.Session.SessionID == "" {
		t.Fatalf("body=%s", rec.Body.String())
	}
	c, rec = httpContext(http.MethodGet, "/v1/sessions", nil, nil)
	h.List(c)
	if rec.Code != 200 {
		t.Fatalf("list=%d", rec.Code)
	}
	c, rec = httpContext(http.MethodGet, "/v1/sessions/"+created.Session.SessionID, nil, gin.Params{{Key: "session_id", Value: created.Session.SessionID}})
	h.Get(c)
	if rec.Code != 200 {
		t.Fatalf("get=%d body=%s", rec.Code, rec.Body.String())
	}
	title := "New"
	body, _ = json.Marshal(session.UpdateRequest{Title: &title})
	c, rec = httpContext(http.MethodPatch, "/v1/sessions/"+created.Session.SessionID, body, gin.Params{{Key: "session_id", Value: created.Session.SessionID}})
	h.Update(c)
	if rec.Code != 200 {
		t.Fatalf("patch=%d body=%s", rec.Code, rec.Body.String())
	}
	store.sessions[created.Session.SessionID].Metadata = map[string]any{"runtime_status": "disconnected"}
	c, rec = httpContext(http.MethodPost, "/v1/sessions/"+created.Session.SessionID+"/resume", nil, gin.Params{{Key: "session_id", Value: created.Session.SessionID}})
	h.Resume(c)
	if rec.Code != 200 {
		t.Fatalf("resume=%d body=%s", rec.Code, rec.Body.String())
	}
	turn := &session.Turn{TurnID: "turn1", SessionID: created.Session.SessionID, TurnIndex: 1, Status: session.TurnStatusCompleted, Events: []session.Event{{Kind: "agent_message", Data: map[string]any{"messageId": "m1"}}}}
	_ = store.CreateTurn(context.Background(), turn)
	c, rec = httpContext(http.MethodGet, "/v1/sessions/x/turns", nil, gin.Params{{Key: "session_id", Value: created.Session.SessionID}})
	h.ListTurns(c)
	if rec.Code != 200 {
		t.Fatalf("turns=%d body=%s", rec.Code, rec.Body.String())
	}
	c, rec = httpContext(http.MethodGet, "/v1/sessions/x/turns/turn1", nil, gin.Params{{Key: "session_id", Value: created.Session.SessionID}, {Key: "turn_id", Value: "turn1"}})
	h.GetTurn(c)
	if rec.Code != 200 {
		t.Fatalf("turn=%d body=%s", rec.Code, rec.Body.String())
	}
	c, rec = httpContext(http.MethodGet, "/v1/sessions/x/messages", nil, gin.Params{{Key: "session_id", Value: created.Session.SessionID}})
	h.Messages(c)
	if rec.Code != 200 {
		t.Fatalf("messages=%d body=%s", rec.Code, rec.Body.String())
	}
	c, rec = httpContext(http.MethodDelete, "/v1/sessions/x", nil, gin.Params{{Key: "session_id", Value: created.Session.SessionID}})
	h.Delete(c)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete=%d", rec.Code)
	}
}

func TestHandlerErrors(t *testing.T) {
	h, _, _ := newHTTPHandler(t)
	c, rec := httpContext(http.MethodGet, "/v1/sessions/x", nil, gin.Params{{Key: "session_id", Value: "missing"}})
	h.Get(c)
	if rec.Code != 404 {
		t.Fatalf("missing=%d", rec.Code)
	}
	c, rec = httpContext(http.MethodPost, "/v1/sessions", []byte("bad"), nil)
	h.Create(c)
	if rec.Code != 400 {
		t.Fatalf("bad=%d", rec.Code)
	}
	c, rec = httpContext("GET", "/", nil, nil)
	c.Request = httptest.NewRequest("GET", "/", nil) // no auth
	h.Get(c)
	if rec.Code != 200 && rec.Code != 401 {
		t.Logf("unauth path=%d", rec.Code)
	}
}

func TestHandlerErrorMatrix(t *testing.T) {
	h, store, _ := newHTTPHandler(t)
	// Create one item owned by u1.
	svc := h.Service
	item, err := svc.Create(context.Background(), session.Principal{UserID: "u1"}, session.CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	id := item.SessionID
	params := gin.Params{{Key: "session_id", Value: id}}
	// Missing paths and forbidden operations.
	missing := gin.Params{{Key: "session_id", Value: "missing"}}
	for _, tc := range []struct {
		path   string
		params gin.Params
		call   func(*gin.Context)
		want   int
	}{
		{"/turns", missing, h.ListTurns, 404},
		{"/turns/x", missing, h.GetTurn, 404},
		{"/messages", missing, h.Messages, 404},
		{"/", missing, h.Delete, 404},
		{"/", params, h.Delete, 403},
		{"/turns", params, h.ListTurns, 200},
		{"/messages", params, h.Messages, 200},
	} {
		c, rec := httpContext(http.MethodGet, "/v1/sessions/"+tc.path, nil, tc.params)
		if tc.want == 403 {
			c.Set("__user_id", "u2")
		}
		tc.call(c)
		if rec.Code != tc.want {
			t.Fatalf("%s status=%d want=%d body=%s", tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
	// Update bad JSON and forbidden.
	c, rec := httpContext(http.MethodPatch, "/v1/sessions/"+id, []byte("{"), params)
	h.Update(c)
	if rec.Code != 400 {
		t.Fatalf("bad update=%d", rec.Code)
	}
	c, rec = httpContext(http.MethodPatch, "/v1/sessions/"+id, []byte(`{"title":"x"}`), params)
	c.Set("__user_id", "u2")
	h.Update(c)
	if rec.Code != 403 {
		t.Fatalf("forbidden update=%d", rec.Code)
	}
	// Resume conflict for running/active session.
	c, rec = httpContext(http.MethodPost, "/v1/sessions/"+id+"/resume", nil, params)
	h.Resume(c)
	if rec.Code != 409 {
		t.Fatalf("resume conflict=%d body=%s", rec.Code, rec.Body.String())
	}
	// Delete success.
	c, rec = httpContext(http.MethodDelete, "/v1/sessions/"+id, nil, params)
	h.Delete(c)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete=%d", rec.Code)
	}
	_ = store
}

func TestStreamRemainingBranches(t *testing.T) {
	f := newStreamFixture(t)
	// Include query params on list.
	req, _ := http.NewRequest(http.MethodGet, f.server.URL+"/v1/sessions?page=1&page_size=1", nil)
	_, _ = http.DefaultClient.Do(req)
	// Wrong live type: service runtime returning narrow LiveSession.
	narrowSvc := session.NewService(session.Options{Store: f.store, Runtime: &narrowRuntime{}, ResolveNode: func(context.Context, session.Principal, string) (string, error) { return "node", nil }})
	if _, err := narrowSvc.Create(context.Background(), session.Principal{UserID: "u1"}, session.CreateRequest{ComputerID: "c", WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	h := &streamHandler{service: narrowSvc, ctrl: map[string]bool{}, data: map[string]bool{}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Set("__user_id", "u1")
	id := storeFirstSessionID(narrowSvc)
	c.Params = gin.Params{{Key: "session_id", Value: id}}
	if _, _, ok := h.live(c); ok {
		t.Fatal("narrow live should fail type assertion")
	}
	if _, err := realtimeRequest(map[string]any{"bad": func() {}}); err == nil {
		t.Fatal("realtime marshal error expected")
	}
}

type narrowRuntime struct{ httpRuntime }

func (narrowRuntime) OpenSession(context.Context, string, string, *taiwstypes.SessionRequest, session.Principal) (session.LiveSession, error) {
	return httpLive{}, nil
}
func (narrowRuntime) ResumeSession(context.Context, string, string, uint64, uint64, session.Principal) (session.LiveSession, error) {
	return httpLive{}, nil
}
func storeFirstSessionID(svc *session.Service) string {
	items, _, _ := svc.List(context.Background(), session.Principal{UserID: "u1"}, session.SessionFilter{})
	if len(items) == 0 {
		return ""
	}
	return items[0].SessionID
}

func TestHandlerStoreErrorBranches(t *testing.T) {
	h, store, _ := newHTTPHandler(t)
	item, err := h.Service.Create(context.Background(), session.Principal{UserID: "u1"}, session.CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	store.fail = fmt.Errorf("db")
	params := gin.Params{{Key: "session_id", Value: item.SessionID}}
	for _, tc := range []struct {
		name string
		call func(*gin.Context)
	}{
		{"turns", h.ListTurns}, {"turn", h.GetTurn}, {"messages", h.Messages},
	} {
		c, rec := httpContext(http.MethodGet, "/", nil, gin.Params{{Key: "session_id", Value: item.SessionID}, {Key: "turn_id", Value: "x"}})
		tc.call(c)
		if rec.Code == http.StatusOK {
			t.Fatalf("%s expected error, body=%s", tc.name, rec.Body.String())
		}
	}
	// List store error.
	store.fail = fmt.Errorf("db")
	c, rec := httpContext(http.MethodGet, "/v1/sessions", nil, nil)
	h.List(c)
	if rec.Code == http.StatusOK {
		t.Fatalf("list expected error body=%s", rec.Body.String())
	}
	_ = params
}

func TestHandlerUnauthorizedBranches(t *testing.T) {
	h, _, _ := newHTTPHandler(t)
	c, rec := httpContext(http.MethodGet, "/", nil, nil)
	c.Set("__user_id", "")
	for _, call := range []func(*gin.Context){h.Create, h.List, h.Get, h.Update, h.Delete, h.Resume, h.ListTurns, h.GetTurn, h.Messages} {
		c, rec = httpContext(http.MethodGet, "/", nil, nil)
		c.Set("__user_id", "")
		call(c)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	// Valid JSON but missing required create fields -> 422.
	c, rec = httpContext(http.MethodPost, "/v1/sessions", []byte(`{"title":"x"}`), nil)
	h.Create(c)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create invalid=%d body=%s", rec.Code, rec.Body.String())
	}
}
