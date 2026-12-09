package sessions

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	taiwstypes "github.com/yaoapp/tai-golang/types"
	"github.com/yaoapp/yao/modules/session"
)

type fullLive struct {
	taiwstypes.Session
	events  chan *taiwstypes.SessionMsg
	actions chan *taiwstypes.SessionMsg
	audio   chan *taiwstypes.AudioFrame
	render  chan *taiwstypes.RenderEvent
	motion  chan *taiwstypes.MotionFrame
	calls   map[string]int
	done    chan struct{}
	started *taiwstypes.RealtimeStartedData
}

func newFullLive() *fullLive {
	return &fullLive{events: make(chan *taiwstypes.SessionMsg, 16), actions: make(chan *taiwstypes.SessionMsg, 16), audio: make(chan *taiwstypes.AudioFrame, 4), render: make(chan *taiwstypes.RenderEvent, 4), motion: make(chan *taiwstypes.MotionFrame, 4), calls: map[string]int{}, done: make(chan struct{})}
}
func (f *fullLive) ID() string                           { return "live" }
func (f *fullLive) Status() taiwstypes.SessionStatus     { return taiwstypes.SessionRunning }
func (f *fullLive) Prompt(*taiwstypes.UserMessage) error { f.calls["prompt"]++; return nil }
func (f *fullLive) Followup(*taiwstypes.UserMessage) (taiwstypes.Disposition, error) {
	f.calls["followup"]++
	return "handled", nil
}
func (f *fullLive) Steer(*taiwstypes.UserMessage) (taiwstypes.Disposition, error) {
	f.calls["steer"]++
	return "handled", nil
}
func (f *fullLive) Cancel() error               { f.calls["cancel"]++; return nil }
func (f *fullLive) Close(context.Context) error { f.calls["close"]++; return nil }
func (f *fullLive) RecvAction() (*taiwstypes.SessionMsg, error) {
	msg, ok := <-f.actions
	if !ok {
		return nil, fmt.Errorf("closed")
	}
	return msg, nil
}
func (f *fullLive) RecvEvent() (*taiwstypes.SessionMsg, error) {
	msg, ok := <-f.events
	if !ok {
		return nil, fmt.Errorf("closed")
	}
	return msg, nil
}
func (f *fullLive) LastRealtimeStarted() (*taiwstypes.RealtimeStartedData, bool) {
	if f.started == nil {
		return nil, false
	}
	copy := *f.started
	return &copy, true
}
func (f *fullLive) UpdateSession(context.Context, *taiwstypes.SessionUpdateOptions) error {
	f.calls["update_session"]++
	return nil
}
func (f *fullLive) SetConfigOption(string, *taiwstypes.ConfigOptionValue) error {
	f.calls["set_config_option"]++
	return nil
}
func (f *fullLive) StartRealtime(*taiwstypes.RealtimeRequest) error {
	f.calls["start_realtime"]++
	return nil
}
func (f *fullLive) StopRealtime() error {
	f.calls["stop_realtime"]++
	select {
	case f.actions <- &taiwstypes.SessionMsg{Kind: "realtime.stopped", Data: []byte(`{}`)}:
	default:
	}
	return nil
}
func (f *fullLive) UpdateRealtime(*taiwstypes.RealtimeUpdateOptions) error {
	f.calls["update_realtime"]++
	return nil
}
func (f *fullLive) AudioAppend([]byte) error { f.calls["audio_append"]++; return nil }
func (f *fullLive) AudioCommit() error       { f.calls["audio_commit"]++; return nil }
func (f *fullLive) AudioClear() error        { f.calls["audio_clear"]++; return nil }
func (f *fullLive) AudioInterrupt() error    { f.calls["audio_interrupt"]++; return nil }
func (f *fullLive) ResponseCreate() error    { f.calls["response_create"]++; return nil }
func (f *fullLive) ResolvePermission(string, *taiwstypes.PermissionResponse) error {
	f.calls["permission"]++
	return nil
}
func (f *fullLive) ResolveElicitation(string, *taiwstypes.ElicitationResponse) error {
	f.calls["elicitation"]++
	return nil
}
func (f *fullLive) UpdateQueue(*taiwstypes.QueueAction) error  { f.calls["queue"]++; return nil }
func (f *fullLive) RecvAudio() <-chan *taiwstypes.AudioFrame   { return f.audio }
func (f *fullLive) RecvRender() <-chan *taiwstypes.RenderEvent { return f.render }
func (f *fullLive) RecvMotion() <-chan *taiwstypes.MotionFrame { return f.motion }
func (f *fullLive) Done() <-chan struct{}                      { return f.done }

type fullRuntime struct{ live *fullLive }

func (r *fullRuntime) OpenSession(context.Context, string, string, *taiwstypes.SessionRequest, session.Principal) (session.LiveSession, error) {
	return r.live, nil
}
func (r *fullRuntime) ResumeSession(context.Context, string, string, uint64, uint64, session.Principal) (session.LiveSession, error) {
	return r.live, nil
}
func (r *fullRuntime) CloseSession(context.Context, string, string) error { return nil }

type streamFixture struct {
	service *session.Service
	store   *httpStore
	live    *fullLive
	server  *httptest.Server
	id      string
}

func newStreamFixture(t *testing.T) *streamFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := &httpStore{sessions: map[string]*session.Session{}, turns: map[string][]*session.Turn{}}
	live := newFullLive()
	rt := &fullRuntime{live: live}
	seq := 0
	service := session.NewService(session.Options{
		Store: store, Runtime: rt,
		IDs:         func() string { seq++; return fmt.Sprintf("sess_%d", seq) },
		Now:         func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) },
		ResolveNode: func(context.Context, session.Principal, string) (string, error) { return "node", nil },
		ResolveLLM: func(context.Context, session.Principal, string, string) ([]byte, error) {
			return []byte(`{"primary":{"model":"m"}}`), nil
		},
	})
	item, err := service.Create(context.Background(), session.Principal{UserID: "u1", TeamID: "t1"}, session.CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	group := router.Group("/v1/sessions")
	guard := func(c *gin.Context) { c.Set("__user_id", "u1"); c.Set("__team_id", "t1"); c.Next() }
	AttachStreams(group, guard, service)
	AttachBranches(group, guard, service, fakeBranches{})
	Attach(group, guard, service)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return &streamFixture{service: service, store: store, live: live, server: server, id: item.SessionID}
}
func (f *streamFixture) wsURL(t *testing.T, tail string) string {
	t.Helper()
	return "ws" + strings.TrimPrefix(f.server.URL, "http") + "/v1/sessions/" + f.id + "/" + tail
}
func (f *streamFixture) dial(t *testing.T, tail string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(f.wsURL(t, tail), http.Header{})
	if err != nil {
		t.Fatalf("dial %s: %v", tail, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}
func writeFrame(t *testing.T, conn *websocket.Conn, kind string, data map[string]any) {
	t.Helper()
	if err := conn.WriteJSON(map[string]any{"kind": kind, "data": data}); err != nil {
		t.Fatal(err)
	}
}
func readFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var frame map[string]any
	if err := conn.ReadJSON(&frame); err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return frame
}

type fakeBranches struct{}

func (fakeBranches) List(context.Context, session.Principal, string) ([]BranchDTO, error) {
	return []BranchDTO{{Name: "main", Head: "x"}}, nil
}
func (fakeBranches) Get(context.Context, session.Principal, string, string) (*BranchDTO, error) {
	return &BranchDTO{Name: "feature", Head: "x"}, nil
}
func (fakeBranches) Delete(context.Context, session.Principal, string, string) error { return nil }
func (fakeBranches) Create(context.Context, session.Principal, string, string, string) error {
	return nil
}

func TestControlFrames(t *testing.T) {
	f := newStreamFixture(t)
	conn := f.dial(t, "ctrl")
	writeFrame(t, conn, "read", map[string]any{"limit": 5})
	if frame := readFrame(t, conn); frame["kind"] != "read_complete" {
		t.Fatalf("read=%+v", frame)
	}
	writeFrame(t, conn, "prompt", map[string]any{"message": "hello"})
	if frame := readFrame(t, conn); frame["kind"] != "action.accepted" {
		t.Fatalf("prompt=%+v", frame)
	}
	writeFrame(t, conn, "followup", map[string]any{"message": "more"})
	writeFrame(t, conn, "steer", map[string]any{"message": "side"})
	writeFrame(t, conn, "resolve_permission", map[string]any{"request_id": "p1", "response": map[string]any{"outcome": "selected", "optionId": "o1"}})
	writeFrame(t, conn, "resolve_elicitation", map[string]any{"id": "e1", "response": map[string]any{"action": "accept"}})
	writeFrame(t, conn, "update_queue", map[string]any{"action": "clear"})
	writeFrame(t, conn, "update_realtime", map[string]any{"audio": map[string]any{"sample_rate": 24000}})
	writeFrame(t, conn, "audio_commit", nil)
	writeFrame(t, conn, "audio_clear", nil)
	writeFrame(t, conn, "audio_interrupt", nil)
	writeFrame(t, conn, "response_create", nil)
	f.live.started = &taiwstypes.RealtimeStartedData{Capabilities: []byte(`{"audio":true}`), AudioChannelID: 1, MotionChannelID: 2}
	writeFrame(t, conn, "update_session", map[string]any{"model": "m"})
	writeFrame(t, conn, "set_config_option", map[string]any{"configId": "model", "value": map[string]any{"type": "id", "value": "m"}})
	writeFrame(t, conn, "start_realtime", map[string]any{"model": "x"})
	writeFrame(t, conn, "stop_realtime", nil)
	writeFrame(t, conn, "cancel", nil)
	writeFrame(t, conn, "unknown", nil)
	writeFrame(t, conn, "prompt", map[string]any{})
	writeFrame(t, conn, "followup", map[string]any{})
	writeFrame(t, conn, "steer", map[string]any{})
	writeFrame(t, conn, "resolve_permission", map[string]any{})
	writeFrame(t, conn, "resolve_elicitation", map[string]any{})
	writeFrame(t, conn, "update_queue", map[string]any{"action": "clear"})
	time.Sleep(100 * time.Millisecond)
	for _, key := range []string{"prompt", "followup", "steer", "permission", "elicitation", "queue", "update_realtime", "audio_commit", "audio_clear", "audio_interrupt", "response_create", "start_realtime", "stop_realtime", "cancel", "update_session", "set_config_option"} {
		if f.live.calls[key] == 0 {
			t.Fatalf("missing call %s: %+v", key, f.live.calls)
		}
	}
}

func TestControlCloseAndInvalidAuth(t *testing.T) {
	f := newStreamFixture(t)
	conn := f.dial(t, "ctrl")
	writeFrame(t, conn, "close", nil)
	time.Sleep(50 * time.Millisecond)
	if f.live.calls["close"] == 0 {
		t.Fatal("close not called")
	}
	// Unauthorized route: a second router without guard on the same handler.
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/v1/sessions")
	AttachStreams(group, func(c *gin.Context) {}, f.service)
	srv := httptest.NewServer(router)
	defer srv.Close()
	_, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/sessions/"+f.id+"/ctrl", nil)
	if err == nil {
		t.Fatal("expected unauthorized handshake")
	}
}

func TestDataFramesAndAudioRenderMotion(t *testing.T) {
	f := newStreamFixture(t)
	// Active turn required for terminal persistence.
	if _, err := f.service.BeginTurn(context.Background(), session.Principal{UserID: "u1"}, f.id, map[string]any{"message": "hi"}); err != nil {
		t.Fatal(err)
	}
	dataConn := f.dial(t, "data")
	f.live.events <- &taiwstypes.SessionMsg{Seq: 1, Kind: "agent_message", Data: []byte(`{"messageId":"m1"}`)}
	if frame := readFrame(t, dataConn); frame["kind"] != "agent_message" {
		t.Fatalf("event=%+v", frame)
	}
	f.live.events <- &taiwstypes.SessionMsg{Seq: 2, Kind: "state_update", Data: []byte(`{"state":"idle","stopReason":"end_turn"}`)}
	if frame := readFrame(t, dataConn); frame["kind"] != "state_update" {
		t.Fatalf("state=%+v", frame)
	}
	time.Sleep(50 * time.Millisecond)
	if len(f.store.turns[f.id]) != 1 {
		t.Fatalf("turns=%d", len(f.store.turns[f.id]))
	}
	_ = dataConn.Close()

	// Audio proxy.
	audioConn := f.dial(t, "audio")
	f.live.audio <- &taiwstypes.AudioFrame{Data: []byte("pcm")}
	_ = audioConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, data, err := audioConn.ReadMessage(); err != nil || string(data) != "pcm" {
		t.Fatalf("audio=%q err=%v", data, err)
	}
	if err := audioConn.WriteMessage(websocket.BinaryMessage, []byte("in")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if f.live.calls["audio_append"] == 0 {
		t.Fatal("audio append not called")
	}
	close(f.live.audio)
	time.Sleep(50 * time.Millisecond)
	_ = audioConn.Close()

	renderConn := f.dial(t, "render")
	f.live.render <- &taiwstypes.RenderEvent{Type: "transcript.done", Transcript: "ok"}
	if frame := readFrame(t, renderConn); frame["type"] != "transcript.done" {
		t.Fatalf("render=%+v", frame)
	}
	close(f.live.render)
	time.Sleep(50 * time.Millisecond)
	_ = renderConn.Close()

	motionConn := f.dial(t, "motion")
	f.live.motion <- &taiwstypes.MotionFrame{FrameSeq: 7}
	if frame := readFrame(t, motionConn); int(frame["frame_seq"].(float64)) != 7 {
		t.Fatalf("motion=%+v", frame)
	}
	close(f.live.motion)
	time.Sleep(50 * time.Millisecond)
}

func TestDataErrorPathAndSingleReader(t *testing.T) {
	f := newStreamFixture(t)
	first := f.dial(t, "data")
	// second data connection must be rejected with a failed handshake.
	if _, _, err := websocket.DefaultDialer.Dial(f.wsURL(t, "data"), nil); err == nil {
		t.Fatal("expected data conflict")
	}
	close(f.live.events)
	_ = first.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, _ = first.ReadMessage()
	_ = first.Close()

	ctrl := f.dial(t, "ctrl")
	if _, _, err := websocket.DefaultDialer.Dial(f.wsURL(t, "ctrl"), nil); err == nil {
		t.Fatal("expected ctrl conflict")
	}
	_ = ctrl.Close()
}

func TestBranchRoutes(t *testing.T) {
	f := newStreamFixture(t)
	resp, err := http.Get(f.server.URL + "/v1/sessions/" + f.id + "/branches")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("branches=%d", resp.StatusCode)
	}
	body := `{"name":"feature","from":"` + f.id + `"}`
	req, _ := http.NewRequest(http.MethodPost, f.server.URL+"/v1/sessions/"+f.id+"/branches", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("branch create status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	resp, err = http.Get(f.server.URL + "/v1/sessions/" + f.id + "/branches/feature")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("branch get status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	req, _ = http.NewRequest(http.MethodDelete, f.server.URL+"/v1/sessions/"+f.id+"/branches/feature", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("branch delete status=%v err=%v", resp, err)
	}
}

func TestStreamHelperBranches(t *testing.T) {
	if decodeMap(nil) == nil {
		t.Fatal("nil decode")
	}
	if intFromAny(float64(3), 0) != 3 || intFromAny(4, 0) != 4 || intFromAny("x", 7) != 7 {
		t.Fatal("intFromAny")
	}
	if msg := messageFromMap(map[string]any{"content": []any{map[string]any{"type": "text", "text": "hi"}}}); msg == nil || len(msg.Content) == 0 {
		t.Fatalf("content msg=%+v", msg)
	}
	if msg := messageFromMap(map[string]any{"id": "x", "message": "hi", "attachments": []any{map[string]any{"path": "a"}}}); msg == nil {
		t.Fatal("attachment msg")
	}
}

func TestStreamLiveErrors(t *testing.T) {
	f := newStreamFixture(t)
	handler := &streamHandler{service: f.service, ctrl: map[string]bool{}, data: map[string]bool{}}
	// Missing auth.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Params = gin.Params{{Key: "session_id", Value: f.id}}
	if _, _, ok := handler.live(c); ok {
		t.Fatal("missing auth should fail")
	}
	// Missing session.
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Set("__user_id", "u1")
	c.Params = gin.Params{{Key: "session_id", Value: "missing"}}
	if _, _, ok := handler.live(c); ok {
		t.Fatal("missing session should fail")
	}
	// No live session.
	if err := f.service.Delete(context.Background(), session.Principal{UserID: "u1"}, f.id); err != nil {
		t.Fatal(err)
	}
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Set("__user_id", "u1")
	c.Params = gin.Params{{Key: "session_id", Value: f.id}}
	if _, _, ok := handler.live(c); ok {
		t.Fatal("missing live should fail")
	}
}

func TestBranchErrorBranches(t *testing.T) {
	f := newStreamFixture(t)
	// Invalid name and empty body.
	req, _ := http.NewRequest(http.MethodPost, f.server.URL+"/v1/sessions/"+f.id+"/branches", strings.NewReader(`{"name":"`+f.id+`"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid branch=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	req, _ = http.NewRequest(http.MethodPost, f.server.URL+"/v1/sessions/"+f.id+"/branches", strings.NewReader("bad"))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad body=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Provider errors.
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/v1/sessions")
	guard := func(c *gin.Context) { c.Set("__user_id", "u1"); c.Next() }
	AttachBranches(group, guard, f.service, errBranches{})
	srv := httptest.NewServer(router)
	defer srv.Close()
	resp, err = http.Get(srv.URL + "/v1/sessions/" + f.id + "/branches")
	if err != nil || resp.StatusCode == http.StatusOK {
		t.Fatalf("branch list error=%v status=%v", err, resp)
	}
	_ = resp.Body.Close()
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/sessions/"+f.id+"/branches", strings.NewReader(`{"name":"feature"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode == http.StatusCreated {
		t.Fatalf("branch create error=%v status=%v", err, resp)
	}
	_ = resp.Body.Close()
	resp, err = http.Get(srv.URL + "/v1/sessions/missing/branches")
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("branch missing=%v status=%v", err, resp)
	}
	_ = resp.Body.Close()
}

type errBranches struct{}

func (errBranches) List(context.Context, session.Principal, string) ([]BranchDTO, error) {
	return nil, fmt.Errorf("list")
}
func (errBranches) Get(context.Context, session.Principal, string, string) (*BranchDTO, error) {
	return nil, fmt.Errorf("get")
}
func (errBranches) Delete(context.Context, session.Principal, string, string) error {
	return fmt.Errorf("delete")
}
func (errBranches) Create(context.Context, session.Principal, string, string, string) error {
	return fmt.Errorf("create")
}

func TestAttachRESTRoutes(t *testing.T) {
	f := newStreamFixture(t)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/v1/sessions")
	guard := func(c *gin.Context) { c.Set("__user_id", "u1"); c.Next() }
	Attach(group, guard, f.service)
	AttachBranches(group, guard, f.service, nil)
	srv := httptest.NewServer(router)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/v1/sessions")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("list=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
}

func TestRealtimeEventRelayAndPersistence(t *testing.T) {
	f := newStreamFixture(t)
	if _, err := f.service.StartRealtime(context.Background(), session.Principal{UserID: "u1"}, f.id, map[string]any{"model": "x"}); err != nil {
		t.Fatal(err)
	}
	handler := &streamHandler{service: f.service, ctrl: map[string]bool{}, data: map[string]bool{}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Params = gin.Params{{Key: "session_id", Value: f.id}}
	handler.persistRealtimeEvent(c, "realtime.started", map[string]any{"capabilities": map[string]any{"audio": true}, "audio_channel_id": float64(2), "motion_channel_id": float64(3)})
	if f.store.realtimeFields["status"] != session.RealtimeActive {
		t.Logf("activate direct err=%v", f.service.ActivateRealtime(context.Background(), f.id, map[string]any{"audio": true}, map[string]any{}))
		t.Fatalf("started fields=%+v", f.store.realtimeFields)
	}
	handler.persistRealtimeEvent(c, "realtime.updated", map[string]any{"audio": map[string]any{"voice": "x"}})
	handler.persistRealtimeEvent(c, "realtime.stopped", nil)
	if f.store.snapshot == nil || f.store.snapshot.Status != "final" {
		t.Fatalf("final snapshot=%+v", f.store.snapshot)
	}
	// Error event path.
	if _, err := f.service.StartRealtime(context.Background(), session.Principal{UserID: "u1"}, f.id, nil); err != nil {
		t.Fatal(err)
	}
	handler.persistRealtimeEvent(c, "realtime.error", map[string]any{"code": "x", "message": "bad"})
	if f.store.realtimeFields["status"] != session.RealtimeError {
		t.Fatalf("error fields=%+v", f.store.realtimeFields)
	}
}

func TestRealtimeRelayWritesCtrlEvent(t *testing.T) {
	f := newStreamFixture(t)
	conn := f.dial(t, "ctrl")
	writeFrame(t, conn, "start_realtime", map[string]any{"providers": map[string]any{"primary": map[string]any{"provider_id": "openai", "model": "gpt-realtime-mini"}}})
	if frame := readFrame(t, conn); frame["kind"] != "realtime.started" {
		t.Fatalf("start frame=%+v", frame)
	}
	f.live.actions <- &taiwstypes.SessionMsg{Kind: "realtime.updated", Data: []byte(`{"audio":{"voice":"x"}}`)}
	if frame := readFrame(t, conn); frame["kind"] != "realtime.updated" {
		t.Fatalf("relay frame=%+v", frame)
	}
	close(f.live.actions)
}

func TestRealtimeResolverError(t *testing.T) {
	f := newStreamFixture(t)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/v1/sessions")
	guard := func(c *gin.Context) { c.Set("__user_id", "u1"); c.Next() }
	AttachStreams(group, guard, f.service, func(context.Context, session.Principal, map[string]any) error { return fmt.Errorf("no key") })
	srv := httptest.NewServer(router)
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/sessions/"+f.id+"/ctrl", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	writeFrame(t, conn, "start_realtime", map[string]any{"providers": map[string]any{"primary": map[string]any{"provider_id": "openai", "model": "x"}}})
	frame := readFrame(t, conn)
	if frame["kind"] != "error" {
		t.Fatalf("resolver frame=%+v", frame)
	}
}

func TestRealtimeStoppedRelay(t *testing.T) {
	f := newStreamFixture(t)
	conn := f.dial(t, "ctrl")
	writeFrame(t, conn, "start_realtime", map[string]any{"providers": map[string]any{"primary": map[string]any{"provider_id": "openai", "model": "x"}}})
	_ = readFrame(t, conn)
	f.live.actions <- &taiwstypes.SessionMsg{Kind: "realtime.stopped", Data: []byte(`{}`)}
	if frame := readFrame(t, conn); frame["kind"] != "realtime.stopped" {
		t.Fatalf("stopped frame=%+v", frame)
	}
}

func TestRealtimeStartedCarriesSDKPayload(t *testing.T) {
	f := newStreamFixture(t)
	f.live.started = &taiwstypes.RealtimeStartedData{Capabilities: []byte(`{"audio":true,"motion":true}`), AudioChannelID: 7, MotionChannelID: 9}
	conn := f.dial(t, "ctrl")
	writeFrame(t, conn, "start_realtime", map[string]any{"providers": map[string]any{"primary": map[string]any{"provider_id": "openai", "model": "x"}}})
	frame := readFrame(t, conn)
	if frame["kind"] != "realtime.started" {
		t.Fatalf("frame=%+v", frame)
	}
	data, _ := frame["data"].(map[string]any)
	if data["audio_channel_id"] != float64(7) || data["motion_channel_id"] != float64(9) {
		t.Fatalf("data=%+v", data)
	}
	if f.store.realtimeFields["capabilities"] == nil {
		t.Fatalf("capabilities not persisted: %+v", f.store.realtimeFields)
	}
}

func TestDataTitleUpdateAndRealtimeTasks(t *testing.T) {
	f := newStreamFixture(t)
	dataConn := f.dial(t, "data")
	f.live.events <- &taiwstypes.SessionMsg{Seq: 1, Kind: "session_info_update", Data: []byte(`{"title":"Agent Title"}`)}
	readFrame(t, dataConn)
	time.Sleep(50 * time.Millisecond)
	if f.store.sessions[f.id].Title != "Agent Title" {
		t.Fatalf("title=%q", f.store.sessions[f.id].Title)
	}
	_ = dataConn.Close()

	if err := f.service.UpsertRealtimeTask(context.Background(), session.Principal{UserID: "u1"}, f.id, session.RealtimeTask{TaskID: "task-1", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(f.server.URL + "/v1/sessions/" + f.id + "/realtime/tasks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tasks status=%d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "task-1") {
		t.Fatalf("tasks body=%s", body)
	}
}

func TestSessionSettingsHistoryRoutes(t *testing.T) {
	f := newStreamFixture(t)
	// PATCH model on a running Session reaches the live updater.
	req, _ := http.NewRequest(http.MethodPatch, f.server.URL+"/v1/sessions/"+f.id, strings.NewReader(`{"model":"gpt-4o-mini"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch=%d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if f.live.calls["update_session"] == 0 {
		t.Fatal("runtime update not called")
	}

	// in-flight turn is visible via include=running.
	if _, err := f.service.BeginTurn(context.Background(), session.Principal{UserID: "u1"}, f.id, map[string]any{"message": "hi"}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.Get(f.server.URL + "/v1/sessions/" + f.id + "/turns?include=running")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "running") {
		t.Fatalf("turns=%s", body)
	}

	// Message page has real pagination metadata.
	f.store.turns[f.id] = []*session.Turn{
		{TurnID: "t1", SessionID: f.id, Status: session.TurnStatusCompleted, Events: []session.Event{{Kind: "agent_message", Data: map[string]any{"messageId": "m1", "content": []any{map[string]any{"type": "text", "text": "one"}}}}}},
		{TurnID: "t2", SessionID: f.id, Status: session.TurnStatusCompleted, Events: []session.Event{{Kind: "agent_message", Data: map[string]any{"messageId": "m2", "content": []any{map[string]any{"type": "text", "text": "two"}}}}}},
	}
	resp, err = http.Get(f.server.URL + "/v1/sessions/" + f.id + "/messages?limit=1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), `"has_more":true`) {
		t.Fatalf("messages=%s", body)
	}
}

func TestPersistRealtimeTasksAndBranchesErrors(t *testing.T) {
	f := newStreamFixture(t)
	handler := &streamHandler{service: f.service, ctrl: map[string]bool{}, data: map[string]bool{}, realtimeText: map[string]string{}, realtimeEmotion: map[string]any{}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Set("__user_id", "u1")
	c.Params = gin.Params{{Key: "session_id", Value: f.id}}
	handler.persistRealtimeEvent(c, "realtime.task_start", map[string]any{"task_id": "t1", "source": "realtime", "instruction": "do"})
	handler.persistRealtimeEvent(c, "realtime.task_end", map[string]any{"task_id": "t1", "status": "complete"})
	handler.persistRealtimeEvent(c, "realtime.task_cancel", map[string]any{"task_id": "t2", "reason": "cancel"})
	if len(f.store.tasks) < 2 {
		t.Fatalf("tasks=%+v", f.store.tasks)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/v1/sessions")
	guard := func(c *gin.Context) { c.Set("__user_id", "u1"); c.Next() }
	AttachBranches(group, guard, f.service, errBranches{})
	srv := httptest.NewServer(router)
	defer srv.Close()
	for _, path := range []string{"/v1/sessions/" + f.id + "/branches/feature", "/v1/sessions/" + f.id + "/realtime/tasks"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if path == "/v1/sessions/"+f.id+"/branches/feature" && resp.StatusCode == http.StatusOK {
			t.Fatalf("branch get should fail")
		}
		_ = resp.Body.Close()
	}
}

func TestRenderTranscriptAndRealtimeEventRecord(t *testing.T) {
	f := newStreamFixture(t)
	handler := &streamHandler{service: f.service, ctrl: map[string]bool{}, data: map[string]bool{}, realtimeText: map[string]string{}, realtimeEmotion: map[string]any{}}
	handler.recordRenderEvent(f.id, taiwstypes.RenderEvent{Type: "transcript.delta", Content: "hel"})
	handler.recordRenderEvent(f.id, taiwstypes.RenderEvent{Type: "transcript.delta", Content: "lo"})
	handler.recordRenderEvent(f.id, taiwstypes.RenderEvent{Type: "emotion", State: "speaking", Emotion: "happy", Intensity: 2})
	if text, emotion := handler.takeRealtimeTranscript(f.id); text != "hello" || emotion["emotion"] != "happy" {
		t.Fatalf("text=%q emotion=%+v", text, emotion)
	}
}

func TestBranchAndTaskHandlerAuthBranches(t *testing.T) {
	f := newStreamFixture(t)
	bh := &branchHandler{service: f.service, branches: fakeBranches{}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Params = gin.Params{{Key: "session_id", Value: f.id}}
	bh.Get(c)
	bh.Delete(c)
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest("GET", "/", nil)
	c2.Set("__user_id", "u1")
	c2.Params = gin.Params{{Key: "session_id", Value: "missing"}}
	bh.Get(c2)
	bh.Delete(c2)
	h := &Handler{Service: f.service}
	c3, _ := gin.CreateTestContext(httptest.NewRecorder())
	c3.Request = httptest.NewRequest("GET", "/", nil)
	c3.Params = gin.Params{{Key: "session_id", Value: f.id}}
	h.RealtimeTasks(c3)
	c4, _ := gin.CreateTestContext(httptest.NewRecorder())
	c4.Request = httptest.NewRequest("GET", "/", nil)
	c4.Set("__user_id", "u1")
	c4.Params = gin.Params{{Key: "session_id", Value: "missing"}}
	h.RealtimeTasks(c4)
}

func TestRenderEventRecordBranches(t *testing.T) {
	f := newStreamFixture(t)
	h := &streamHandler{realtimeText: map[string]string{}, realtimeEmotion: map[string]any{}}
	h.recordRenderEvent(f.id, taiwstypes.RenderEvent{Type: "transcript.done", Transcript: "done"})
	h.recordRenderEvent(f.id, taiwstypes.RenderEvent{Type: "input_transcript.done", Transcript: "input"})
	h.recordRenderEvent(f.id, taiwstypes.RenderEvent{Type: "emotion", State: "idle", Emotion: "neutral", Intensity: 1})
	if text, _ := h.takeRealtimeTranscript(f.id); text != "input" {
		t.Fatalf("text=%q", text)
	}
}
