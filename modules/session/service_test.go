package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	taiwstypes "github.com/yaoapp/tai-golang/types"
)

type fakeStore struct {
	sessions       map[string]*Session
	turns          map[string][]*Turn
	fail           error
	realtime       *RealtimeSession
	realtimeFields map[string]any
	snapshot       *RealtimeSnapshot
	tasks          []*RealtimeTask
}

func newFakeStore() *fakeStore {
	return &fakeStore{sessions: map[string]*Session{}, turns: map[string][]*Turn{}}
}
func (f *fakeStore) CreateSession(_ context.Context, item *Session) error {
	if f.fail != nil {
		return f.fail
	}
	f.sessions[item.SessionID] = item
	return nil
}
func (f *fakeStore) UpdateSession(_ context.Context, id string, fields map[string]any) error {
	if f.fail != nil {
		return f.fail
	}
	item := f.sessions[id]
	if item == nil {
		return ErrNotFound
	}
	if v, ok := fields["status"].(string); ok {
		item.Status = v
	}
	if v, ok := fields["metadata"].(map[string]any); ok {
		item.Metadata = v
	}
	if v, ok := fields["last_message_at"].(time.Time); ok {
		item.LastMessageAt = &v
	}
	if v, ok := fields["usage"].(map[string]any); ok {
		item.Usage = v
	}
	if v, ok := fields["title"].(string); ok {
		item.Title = v
	}
	return nil
}
func (f *fakeStore) GetSession(_ context.Context, id string) (*Session, error) {
	item := f.sessions[id]
	if item == nil {
		return nil, ErrNotFound
	}
	return item, nil
}
func (f *fakeStore) ListSessions(_ context.Context, p Principal, filter SessionFilter) ([]*Session, int, error) {
	if f.fail != nil {
		return nil, 0, f.fail
	}
	out := []*Session{}
	for _, item := range f.sessions {
		if filter.ComputerID != "" && item.ComputerID != filter.ComputerID {
			continue
		}
		if filter.Status != "" && item.Status != filter.Status {
			continue
		}
		if !p.IsAdmin && p.UserID != "" && item.UserID != p.UserID {
			continue
		}
		out = append(out, item)
	}
	return out, len(out), nil
}
func (f *fakeStore) DeleteSession(_ context.Context, id string) error {
	delete(f.sessions, id)
	return nil
}
func (f *fakeStore) CreateTurn(_ context.Context, turn *Turn) error {
	if f.fail != nil {
		return f.fail
	}
	f.turns[turn.SessionID] = append(f.turns[turn.SessionID], turn)
	return nil
}
func (f *fakeStore) ListTurns(_ context.Context, id string, filter TurnFilter) ([]*Turn, int, error) {
	turns := append([]*Turn(nil), f.turns[id]...)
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
func (f *fakeStore) CreateRealtime(_ context.Context, item *RealtimeSession) error {
	f.realtime = item
	return nil
}
func (f *fakeStore) UpdateRealtime(_ context.Context, id string, fields map[string]any) error {
	f.realtimeFields = fields
	return nil
}
func (f *fakeStore) CreateRealtimeSnapshot(_ context.Context, item *RealtimeSnapshot) error {
	f.snapshot = item
	return nil
}
func (f *fakeStore) UpsertRealtimeTask(_ context.Context, item *RealtimeTask) error {
	f.tasks = append(f.tasks, item)
	return nil
}
func (f *fakeStore) ListRealtimeTasks(_ context.Context, _ string) ([]*RealtimeTask, error) {
	return f.tasks, nil
}
func (f *fakeStore) GetTurn(_ context.Context, sid, tid string) (*Turn, error) {
	for _, turn := range f.turns[sid] {
		if turn.TurnID == tid {
			return turn, nil
		}
	}
	return nil, ErrNotFound
}

type fakeLive struct {
	promptErr, cancelErr, closeErr error
	prompts, follows, steers       int
}

func (f *fakeLive) ID() string                           { return "live" }
func (f *fakeLive) Status() taiwstypes.SessionStatus     { return taiwstypes.SessionRunning }
func (f *fakeLive) Prompt(*taiwstypes.UserMessage) error { f.prompts++; return f.promptErr }
func (f *fakeLive) Followup(*taiwstypes.UserMessage) (taiwstypes.Disposition, error) {
	f.follows++
	return "handled", nil
}
func (f *fakeLive) Steer(*taiwstypes.UserMessage) (taiwstypes.Disposition, error) {
	f.steers++
	return "handled", nil
}
func (f *fakeLive) Cancel() error               { return f.cancelErr }
func (f *fakeLive) Close(context.Context) error { return f.closeErr }

type fakeRuntime struct {
	live               *fakeLive
	openErr, resumeErr error
	opens, resumes     int
}

func (f *fakeRuntime) OpenSession(context.Context, string, string, *taiwstypes.SessionRequest, Principal) (LiveSession, error) {
	f.opens++
	if f.openErr != nil {
		return nil, f.openErr
	}
	return f.live, nil
}
func (f *fakeRuntime) ResumeSession(context.Context, string, string, uint64, uint64, Principal) (LiveSession, error) {
	f.resumes++
	if f.resumeErr != nil {
		return nil, f.resumeErr
	}
	return f.live, nil
}
func (f *fakeRuntime) CloseSession(context.Context, string, string) error { return nil }

func newTestService(store Store, runtime Runtime) *Service {
	seq := 0
	return NewService(Options{
		Store: store, Runtime: runtime,
		Now:         func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) },
		IDs:         func() string { seq++; return "sess_" + string(rune('a'+seq)) },
		ResolveNode: func(context.Context, Principal, string) (string, error) { return "node-1", nil },
	})
}

func TestServiceCreateAndGet(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	p := Principal{UserID: "u1", TeamID: "t1"}
	item, err := svc.Create(context.Background(), p, CreateRequest{Title: "Hello", ComputerID: "cmp", WorkspaceID: "ws", Model: "m", Effort: "balanced"})
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != StatusRunning || item.NodeID != "node-1" || item.UserID != "u1" || rt.opens != 1 {
		t.Fatalf("item=%+v opens=%d", item, rt.opens)
	}
	got, err := svc.Get(context.Background(), Principal{UserID: "u1"}, item.SessionID)
	if err != nil || got.SessionID != item.SessionID {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	if _, err := svc.Get(context.Background(), Principal{UserID: "u2"}, item.SessionID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("forbidden err=%v", err)
	}
	if _, err := svc.Get(context.Background(), Principal{TeamID: "t1"}, item.SessionID); err != nil {
		t.Fatalf("team get err=%v", err)
	}
	if _, err := svc.Get(context.Background(), Principal{IsAdmin: true}, item.SessionID); err != nil {
		t.Fatalf("admin get err=%v", err)
	}
}

func TestServiceCreateValidationAndFailures(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	if _, err := svc.Create(context.Background(), Principal{}, CreateRequest{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("empty user err=%v", err)
	}
	if _, err := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing err=%v", err)
	}
	svc.resolve = func(context.Context, Principal, string) (string, error) { return "", ErrRuntimeUnavailable }
	if _, err := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"}); err == nil {
		t.Fatal("resolve error expected")
	}
	svc.resolve = func(context.Context, Principal, string) (string, error) { return "n", nil }
	svc.validate = func(context.Context, Principal, string) error { return ErrForbidden }
	if _, err := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("validate err=%v", err)
	}
	svc.validate = nil
	rt.openErr = errors.New("open failed")
	if _, err := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"}); err == nil {
		t.Fatal("open error expected")
	}
}

func TestServiceUpdateListDeleteResume(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	title := "New"
	board := "b"
	col := "c"
	updated, err := svc.Update(context.Background(), p, item.SessionID, UpdateRequest{Title: &title, BoardID: &board, ColumnID: &col, RequestParams: map[string]any{"x": 1}, VaultGrants: map[string]any{"g": "1"}, Metadata: map[string]any{"k": "v"}})
	if err != nil || updated.Title != "New" || updated.BoardID != "b" {
		t.Fatalf("update=%+v err=%v", updated, err)
	}
	items, total, err := svc.List(context.Background(), p, SessionFilter{})
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("list total=%d err=%v", total, err)
	}
	if _, _, err := svc.List(context.Background(), Principal{}, SessionFilter{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("list forbidden err=%v", err)
	}
	item.Metadata = map[string]any{"runtime_status": "disconnected"}
	store.sessions[item.SessionID].Metadata = item.Metadata
	if _, err := svc.Resume(context.Background(), p, item.SessionID); err != nil {
		t.Fatalf("resume err=%v", err)
	}
	if err := svc.Delete(context.Background(), p, item.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(context.Background(), p, item.SessionID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted err=%v", err)
	}
}

func TestServiceTurnLifecycle(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	p := Principal{UserID: "u", TeamID: "t"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	turn, err := svc.BeginTurn(context.Background(), p, item.SessionID, map[string]any{"message": "hi"})
	if err != nil || turn.TurnIndex != 0 || svc.ActiveTurn(item.SessionID) == nil {
		t.Fatalf("begin=%+v err=%v", turn, err)
	}
	if err := svc.AppendEvent(item.SessionID, Event{Kind: "agent_message", Data: map[string]any{"messageId": "m1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BeginTurn(context.Background(), p, item.SessionID, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("second begin err=%v", err)
	}
	finished, err := svc.FinishTurn(context.Background(), p, item.SessionID, TurnStatusCompleted, map[string]any{"text": "ok"}, map[string]any{"used": 1}, "")
	if err != nil || finished.Status != TurnStatusCompleted || store.turns[item.SessionID] == nil {
		t.Fatalf("finish=%+v err=%v", finished, err)
	}
	if _, err := svc.FinishTurn(context.Background(), p, item.SessionID, TurnStatusCompleted, nil, nil, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finish again err=%v", err)
	}
	if _, err := svc.FinishTurn(context.Background(), p, item.SessionID, "bad", nil, nil, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad status err=%v", err)
	}
	turns, total, err := svc.ListTurns(context.Background(), item.SessionID, TurnFilter{})
	if err != nil || total != 1 || len(turns) != 1 {
		t.Fatalf("turns=%d err=%v", total, err)
	}
	if _, err := svc.GetTurn(context.Background(), item.SessionID, finished.TurnID); err != nil {
		t.Fatal(err)
	}
	msgs, err := svc.Messages(context.Background(), item.SessionID, 10, "")
	if err != nil || len(msgs) != 1 {
		t.Fatalf("messages=%+v err=%v", msgs, err)
	}
}

func TestServiceResumeErrorsAndReady(t *testing.T) {
	var svc *Service
	if err := svc.ready(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ready=%v", err)
	}
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc = newTestService(store, rt)
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	item.Status = StatusCompleted
	store.sessions[item.SessionID].Status = StatusCompleted
	if _, err := svc.Resume(context.Background(), p, item.SessionID); !errors.Is(err, ErrConflict) {
		t.Fatalf("not resumable err=%v", err)
	}
	rt.resumeErr = errors.New("resume")
	item.Status = StatusRunning
	item.Metadata = map[string]any{"runtime_status": "disconnected"}
	store.sessions[item.SessionID].Status = StatusRunning
	store.sessions[item.SessionID].Metadata = item.Metadata
	if _, err := svc.Resume(context.Background(), p, item.SessionID); err == nil {
		t.Fatal("resume runtime expected")
	}
}

func TestFakeLiveMethods(t *testing.T) {
	live := &fakeLive{}
	if _, err := live.Followup(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := live.Steer(nil); err != nil {
		t.Fatal(err)
	}
	if live.ID() == "" || live.Status() != taiwstypes.SessionRunning {
		t.Fatal("live identity")
	}
}

func TestServiceRealtimeLifecycle(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	realtime, err := svc.StartRealtime(context.Background(), p, item.SessionID, map[string]any{"providers": map[string]any{"primary": map[string]any{"api_key": "secret", "model": "x"}}})
	if err != nil || realtime.NodeID != item.NodeID || store.realtime == nil {
		t.Fatalf("start realtime=%+v err=%v", realtime, err)
	}
	if _, err := svc.StartRealtime(context.Background(), p, item.SessionID, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate realtime=%v", err)
	}
	if err := svc.FinishRealtime(context.Background(), realtime.RealtimeID, RealtimeStopped, map[string]any{"a": 1}); err != nil || store.realtimeFields["status"] != RealtimeStopped {
		t.Fatalf("finish realtime=%v fields=%+v", err, store.realtimeFields)
	}
	if err := svc.FinishRealtimeBySession(context.Background(), item.SessionID, RealtimeStopped); err != nil {
		t.Fatalf("finish by session=%v", err)
	}
	if err := svc.FinishRealtimeBySession(context.Background(), "missing", RealtimeStopped); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing realtime=%v", err)
	}
}

func TestServiceRealtimeBranches(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	if _, err := svc.StartRealtime(context.Background(), Principal{UserID: "u"}, "missing", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing realtime=%v", err)
	}
	item, _ := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if err := svc.FinishRealtime(context.Background(), "r", RealtimeError, nil); err != nil {
		t.Fatal(err)
	}
	if store.realtimeFields["status"] != RealtimeError {
		t.Fatalf("fields=%+v", store.realtimeFields)
	}
	_ = item
}

func TestServiceTerminalStatusesAndErrors(t *testing.T) {
	store := newFakeStore()
	live := &fakeLive{}
	rt := &fakeRuntime{live: live}
	svc := newTestService(store, rt)
	p := Principal{UserID: "u"}
	for _, status := range []string{TurnStatusCancelled, TurnStatusFailed} {
		item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
		if _, err := svc.BeginTurn(context.Background(), p, item.SessionID, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.FinishTurn(context.Background(), p, item.SessionID, status, nil, nil, "end"); err != nil {
			t.Fatal(err)
		}
	}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	empty := ""
	if _, err := svc.Update(context.Background(), p, item.SessionID, UpdateRequest{Title: &empty}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty title=%v", err)
	}
	item.Metadata = map[string]any{"runtime_status": "disconnected"}
	store.sessions[item.SessionID].Metadata = item.Metadata
	nilRuntime := NewService(Options{Store: store})
	if _, err := nilRuntime.Resume(context.Background(), p, item.SessionID); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("resume nil runtime=%v", err)
	}
	if err := svc.Delete(context.Background(), p, item.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := svc.AppendEvent("missing", Event{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("append missing=%v", err)
	}
}

func TestServiceEnsureBranch(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	svc.branch = func(context.Context, Principal, string, string) error { return nil }
	if _, err := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	svc.branch = func(context.Context, Principal, string, string) error { return errors.New("branch") }
	if _, err := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"}); err == nil {
		t.Fatal("branch error expected")
	}
}

func TestServiceResolveWorkspace(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	p := Principal{UserID: "u"}
	svc.workspace = func(context.Context, Principal, string) (string, error) { return "remote-ws", nil }
	item, err := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if err != nil || item.RemoteWorkspaceID != "remote-ws" {
		t.Fatalf("resolve=%+v err=%v", item, err)
	}
	svc.workspace = func(context.Context, Principal, string) (string, error) { return "", ErrForbidden }
	if _, err := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("resolve error=%v", err)
	}
}

func TestServiceResumeRequiresDisconnected(t *testing.T) {
	store := newFakeStore()
	svc := newTestService(store, &fakeRuntime{live: &fakeLive{}})
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if _, err := svc.Resume(context.Background(), p, item.SessionID); !errors.Is(err, ErrConflict) {
		t.Fatalf("running resume=%v", err)
	}
	item.Metadata = map[string]any{"runtime_status": "disconnected"}
	store.sessions[item.SessionID].Metadata = item.Metadata
	if _, err := svc.Resume(context.Background(), p, item.SessionID); err != nil {
		t.Fatalf("disconnected resume=%v", err)
	}
}

func TestServiceRealtimeActivationAndSnapshot(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc := newTestService(store, rt)
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	realtime, err := svc.StartRealtime(context.Background(), p, item.SessionID, map[string]any{"model": "x"})
	if err != nil || store.snapshot == nil || store.snapshot.Status != "initial" || strings.Contains(fmt.Sprint(store.realtime.RequestParams), "secret") {
		t.Fatalf("start=%+v snapshot=%+v err=%v", realtime, store.snapshot, err)
	}
	if err := svc.ActivateRealtime(context.Background(), item.SessionID, map[string]any{"audio": true}, map[string]any{"audio_channel_id": 1}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ActivateRealtime(context.Background(), "missing", nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing activate=%v", err)
	}
	if err := svc.CompleteRealtime(context.Background(), item.SessionID, RealtimeStopped, "hello", map[string]any{"emotion": "x"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if store.snapshot == nil || store.snapshot.Status != "final" || store.snapshot.Transcript != "hello" {
		t.Fatalf("final=%+v", store.snapshot)
	}
	if err := svc.CompleteRealtime(context.Background(), "missing", RealtimeStopped, "", nil, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing complete=%v", err)
	}
}

func TestSanitizeRealtimeParams(t *testing.T) {
	in := map[string]any{"api_key": "x", "key": "y", "providers": map[string]any{"primary": map[string]any{"api_key": "z", "model": "m"}}, "roles": []any{map[string]any{"key": "q", "model": "n"}, "keep"}, "audio": map[string]any{"voice": "alloy"}}
	out := sanitizeRealtimeParams(in)
	text := fmt.Sprint(out)
	if strings.Contains(text, "x") || strings.Contains(text, "z") || strings.Contains(text, "q") {
		t.Fatalf("secret leaked: %s", text)
	}
	if !strings.Contains(text, "alloy") || !strings.Contains(text, "keep") {
		t.Fatalf("sanitized=%s", text)
	}
	if sanitizeRealtimeParams(nil) != nil {
		t.Fatal("nil sanitize")
	}
}

func TestMessagesProjectionChunks(t *testing.T) {
	store := newFakeStore()
	svc := newTestService(store, &fakeRuntime{live: &fakeLive{}})
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	store.turns[item.SessionID] = []*Turn{{TurnID: "t1", SessionID: item.SessionID, TurnIndex: 1, Status: TurnStatusCompleted, Events: []Event{
		{Kind: "agent_message_chunk", Data: map[string]any{"messageId": "m1", "content": map[string]any{"text": "hel"}}},
		{Kind: "agent_message_chunk", Data: map[string]any{"messageId": "m1", "content": map[string]any{"text": "lo"}}},
		{Kind: "agent_message", Data: map[string]any{"messageId": "m2", "content": []any{map[string]any{"type": "text", "text": "done"}}}},
	}}}
	msgs, err := svc.Messages(context.Background(), item.SessionID, 10, "")
	if err != nil || len(msgs) != 2 {
		t.Fatalf("msgs=%+v err=%v", msgs, err)
	}
	if msgs[0]["text"] != "hello" || msgs[1]["text"] != "done" {
		t.Fatalf("msgs=%+v", msgs)
	}
}

func TestNewIDLength(t *testing.T) {
	id := newID()
	if len(id) != 32 || !strings.HasPrefix(id, "sess_") {
		t.Fatalf("id=%q len=%d", id, len(id))
	}
}

type captureEvents struct{ events []string }

func (c *captureEvents) Publish(_ context.Context, typ string, _ any) {
	c.events = append(c.events, typ)
}

func TestServiceUpdateSettingsAndEvents(t *testing.T) {
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	events := &captureEvents{}
	svc := NewService(Options{Store: store, Runtime: rt, Events: events,
		Now:         func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) },
		IDs:         func() string { return "sess_" + fmt.Sprint(len(store.sessions)+1) },
		ResolveNode: func(context.Context, Principal, string) (string, error) { return "node", nil },
		ResolveLLM: func(context.Context, Principal, string, string) ([]byte, error) {
			return []byte(`{"primary":{"model":"m"}}`), nil
		},
	})
	p := Principal{UserID: "u"}
	item, err := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	model, effort := "deepseek-flash", "high"
	if _, err := svc.Update(context.Background(), p, item.SessionID, UpdateRequest{Model: &model, Effort: &effort}); err != nil {
		t.Fatalf("update model=%v", err)
	}
	if item.Model != "deepseek-flash" || item.Effort != "high" {
		t.Fatalf("item=%+v", item)
	}
	lifetime := "persist"
	if _, err := svc.Update(context.Background(), p, item.SessionID, UpdateRequest{Lifetime: &lifetime}); !errors.Is(err, ErrConflict) {
		t.Fatalf("running lifetime err=%v", err)
	}
	item.Status = StatusCompleted
	store.sessions[item.SessionID].Status = StatusCompleted
	if _, err := svc.Update(context.Background(), p, item.SessionID, UpdateRequest{Lifetime: &lifetime, Agent: newString("a"), Approval: newString("writes")}); err != nil {
		t.Fatalf("idle settings=%v", err)
	}
	if item.Lifetime != "persist" || item.Agent != "a" || item.Approval != "writes" {
		t.Fatalf("item=%+v", item)
	}
	if err := svc.UpdateTitle(context.Background(), item.SessionID, "new title"); err != nil {
		t.Fatal(err)
	}
	if item.Title != "new title" {
		t.Fatalf("title=%q", item.Title)
	}
	if len(events.events) == 0 {
		t.Fatal("no events captured")
	}
}

func newString(v string) *string { return &v }

func TestServiceIncludeRunningAndMessagePage(t *testing.T) {
	store := newFakeStore()
	svc := newTestService(store, &fakeRuntime{live: &fakeLive{}})
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if _, err := svc.BeginTurn(context.Background(), p, item.SessionID, map[string]any{"message": "hi"}); err != nil {
		t.Fatal(err)
	}
	turns, _, err := svc.ListTurns(context.Background(), item.SessionID, TurnFilter{IncludeRunning: true})
	if err != nil || len(turns) != 1 || turns[0].Status != TurnStatusRunning {
		t.Fatalf("turns=%+v err=%v", turns, err)
	}
	store.turns[item.SessionID] = []*Turn{{TurnID: "t1", SessionID: item.SessionID, Status: TurnStatusCompleted, Events: []Event{{Kind: "agent_message_chunk", Seq: 1, Data: map[string]any{"messageId": "m1", "content": map[string]any{"text": "hi"}}}}}}
	page, err := svc.MessagesPage(context.Background(), item.SessionID, 1, "")
	if err != nil || len(page.Messages) != 1 || page.LastSeq != 1 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestServiceRealtimeTasks(t *testing.T) {
	store := newFakeStore()
	svc := newTestService(store, &fakeRuntime{live: &fakeLive{}})
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if err := svc.UpsertRealtimeTask(context.Background(), p, item.SessionID, RealtimeTask{TaskID: "task1", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	tasks, err := svc.ListRealtimeTasks(context.Background(), p, item.SessionID)
	if err != nil || len(tasks) != 1 || tasks[0].TaskID != "task1" {
		t.Fatalf("tasks=%+v err=%v", tasks, err)
	}
	if err := svc.UpsertRealtimeTask(context.Background(), p, "missing", RealtimeTask{TaskID: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task=%v", err)
	}
}

func TestServiceSmallBranches(t *testing.T) {
	store := newFakeStore()
	live := &fakeLive{}
	rt := &fakeRuntime{live: live}
	svc := NewService(Options{Store: store, Runtime: rt, Now: func() time.Time { return time.Unix(0, 0) },
		IDs: func() string { return "sess_x" }, ResolveNode: func(context.Context, Principal, string) (string, error) { return "n", nil },
		ResolveLLM: func(context.Context, Principal, string, string) ([]byte, error) { return []byte(`{}`), nil },
	})
	if svc.Now().Unix() != 0 {
		t.Fatal("now")
	}
	if stringValueOr("a", nil) != "a" || stringValueOr("a", newString("b")) != "b" {
		t.Fatal("stringValueOr")
	}
	p := Principal{UserID: "u"}
	item, _ := svc.Create(context.Background(), p, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	model := "m"
	svc.live = map[string]LiveSession{}
	if _, err := svc.Update(context.Background(), p, item.SessionID, UpdateRequest{Model: &model}); err != nil {
		t.Fatal(err)
	}
}
