package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
)

type fakeModel struct {
	rows      []maps.MapStr
	find      maps.MapStr
	err       error
	inserted  bool
	updated   bool
	deleted   bool
	insertErr error
}

func (f *fakeModel) Find(interface{}, model.QueryParam) (maps.MapStr, error) { return f.find, f.err }
func (f *fakeModel) Get(model.QueryParam) ([]maps.MapStr, error)             { return f.rows, f.err }
func (f *fakeModel) Insert([]string, [][]interface{}) error                  { f.inserted = true; return f.insertErr }
func (f *fakeModel) Update(interface{}, maps.MapStrAny) error                { f.updated = true; return f.err }
func (f *fakeModel) Delete(interface{}) error                                { f.deleted = true; return f.err }

func TestModelStoreSessions(t *testing.T) {
	now := time.Now()
	row := maps.MapStr{
		"id": "id1", "session_id": "sess1", "title": "T", "computer_id": "c", "node_id": "n",
		"workspace_id": "w", "status": StatusRunning, "tags": []interface{}{"a", "b"},
		"request_params": map[string]interface{}{"model": "m", "effort": "e"},
		"metadata":       map[string]interface{}{"k": "v"}, "created_at": now, "updated_at": now,
		"last_message_at": now, "__yao_created_by": "u", "__yao_team_id": "team",
	}
	m := &fakeModel{rows: []maps.MapStr{row}, find: row}
	store := &modelStore{sessions: m, turns: m}
	ctx := context.Background()
	item := &Session{ID: "id1", SessionID: "sess1", Title: "T", ComputerID: "c", NodeID: "n", WorkspaceID: "w", Status: StatusRunning, UserID: "u", TeamID: "team", RequestParams: map[string]any{"model": "m", "effort": "e"}}
	if err := store.CreateSession(ctx, item); err != nil || !m.inserted {
		t.Fatalf("create err=%v", err)
	}
	got, err := store.GetSession(ctx, "sess1")
	if err != nil || got.SessionID != "sess1" || got.Model != "m" || got.Effort != "e" || got.UserID != "u" {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	if items, total, err := store.ListSessions(ctx, Principal{UserID: "u"}, SessionFilter{}); err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("list total=%d err=%v", total, err)
	}
	if items, _, err := store.ListSessions(ctx, Principal{IsAdmin: true}, SessionFilter{ComputerID: "c", Status: StatusRunning, Page: 2, PageSize: 1}); err != nil || len(items) != 0 {
		t.Fatalf("page list=%d err=%v", len(items), err)
	}
	if err := store.UpdateSession(ctx, "sess1", map[string]any{"title": "x"}); err != nil || !m.updated {
		t.Fatalf("update err=%v", err)
	}
	if err := store.DeleteSession(ctx, "sess1"); err != nil || !m.deleted {
		t.Fatalf("delete err=%v", err)
	}
	m.err = errors.New("db")
	m.insertErr = errors.New("insert")
	if _, err := store.GetSession(ctx, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get error=%v", err)
	}
	if _, _, err := store.ListSessions(ctx, Principal{}, SessionFilter{}); err == nil {
		t.Fatal("list error expected")
	}
	if err := store.CreateSession(ctx, item); err == nil {
		t.Fatal("create error expected")
	}
	if err := store.UpdateSession(ctx, "x", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteSession(ctx, "x"); err == nil {
		t.Fatal("delete error expected")
	}
}

func TestModelStoreTurns(t *testing.T) {
	now := time.Now()
	row := maps.MapStr{"turn_id": "turn1", "session_id": "sess1", "turn_index": 2, "status": TurnStatusCompleted,
		"input": map[string]interface{}{"message": "hi"}, "output": map[string]interface{}{"text": "ok"},
		"usage": map[string]interface{}{"used": 1}, "computer_id": "c", "node_id": "n",
		"started_at": now, "ended_at": now, "events": []interface{}{map[string]interface{}{"kind": "agent_message", "data": map[string]interface{}{"messageId": "m"}}},
		"request_params": map[string]interface{}{"x": 1}, "metadata": map[string]interface{}{"k": "v"}, "__yao_created_by": "u", "__yao_team_id": "team",
	}
	m := &fakeModel{rows: []maps.MapStr{row}, find: row}
	store := &modelStore{sessions: m, turns: m}
	ctx := context.Background()
	turn := &Turn{TurnID: "turn1", SessionID: "sess1", TurnIndex: 2, Status: TurnStatusCompleted, Input: map[string]any{"message": "hi"}}
	if err := store.CreateTurn(ctx, turn); err != nil || !m.inserted {
		t.Fatalf("create turn err=%v", err)
	}
	got, err := store.GetTurn(ctx, "sess1", "turn1")
	if err != nil || got.TurnID != "turn1" || got.TurnIndex != 2 || len(got.Events) != 1 {
		t.Fatalf("get turn=%+v err=%v", got, err)
	}
	turns, total, err := store.ListTurns(ctx, "sess1", TurnFilter{Limit: 1})
	if err != nil || total != 1 || len(turns) != 1 {
		t.Fatalf("turns=%d err=%v", total, err)
	}
	if _, _, err := store.ListTurns(ctx, "sess1", TurnFilter{Before: "turn1"}); err != nil {
		t.Fatal(err)
	}
	m.rows = nil
	if _, err := store.GetTurn(ctx, "sess1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing err=%v", err)
	}
	m.rows = []maps.MapStr{row}
	m.err = errors.New("db")
	m.insertErr = errors.New("insert")
	if _, err := store.GetTurn(ctx, "sess1", "turn1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error err=%v", err)
	}
	if err := store.CreateTurn(ctx, turn); err == nil {
		t.Fatal("create turn error expected")
	}
	if _, err := store.GetTurn(ctx, "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty err=%v", err)
	}
}

func TestModelStoreRealtimeBranches(t *testing.T) {
	ctx := context.Background()
	if err := (&modelStore{}).CreateRealtime(ctx, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil realtime=%v", err)
	}
	if err := (&modelStore{}).UpdateRealtime(ctx, "", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty realtime=%v", err)
	}
}

func TestStoreHelpersAndNewID(t *testing.T) {
	if stringSlice(`["a"]`)[0] != "a" || stringSlice("bad") != nil {
		t.Fatal("string slice")
	}
	if anySlice([]interface{}{1}) == nil || anySlice("bad") != nil {
		t.Fatal("any slice")
	}
	if mapValue(`{"a":1}`)["a"] != float64(1) || mapValue("bad") != nil {
		t.Fatal("map")
	}
	if eventSlice([]interface{}{map[string]interface{}{"kind": "x"}})[0].Kind != "x" || eventSlice("bad") != nil {
		t.Fatal("events")
	}
	if stringFromMap(map[string]any{"a": "b"}, "a") != "b" || stringValue(map[string]interface{}{"a": []byte("x")}, "a") != "x" {
		t.Fatal("strings")
	}
	if intValue(map[string]interface{}{"a": "2"}, "a") != 2 || timeValue("bad").IsZero() == false {
		t.Fatal("numbers")
	}
	if id := newID(); id == "" {
		t.Fatal("id")
	}
}

func TestStoreAdditionalBranches(t *testing.T) {
	ctx := context.Background()
	if err := (&modelStore{}).CreateSession(ctx, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil session=%v", err)
	}
	if _, err := (&modelStore{}).GetSession(ctx, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nil get session=%v", err)
	}
	if _, _, err := (&modelStore{}).ListTurns(ctx, "", TurnFilter{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty turns=%v", err)
	}
	if err := (&modelStore{sessions: &fakeModel{}}).DeleteSession(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty delete=%v", err)
	}
	if _, err := (&modelStore{turns: &fakeModel{}}).GetTurn(ctx, "s", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty turn=%v", err)
	}
	if len(eventSlice(nil)) != 0 || stringFromMap(map[string]any{"x": 1}, "x") != "" {
		t.Fatal("nil helpers")
	}
}

func TestBuildModelStore(t *testing.T) {
	if buildModelStore(func(string) bool { return false }, func(string) modelAPI { return &fakeModel{} }) != nil {
		t.Fatal("missing models should return nil")
	}
	if buildModelStore(func(string) bool { return true }, func(string) modelAPI { return nil }) != nil {
		t.Fatal("nil select should return nil")
	}
	m := &fakeModel{}
	store := buildModelStore(func(string) bool { return true }, func(string) modelAPI { return m })
	if store == nil {
		t.Fatal("store should be built")
	}
}

func TestModelStoreTeamListFilter(t *testing.T) {
	row := maps.MapStr{"id": "id", "session_id": "s", "status": StatusRunning, "__yao_created_by": "u", "__yao_team_id": "t"}
	m := &fakeModel{rows: []maps.MapStr{row}, find: row}
	store := &modelStore{sessions: m, turns: m}
	if items, total, err := store.ListSessions(context.Background(), Principal{TeamID: "t"}, SessionFilter{}); err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("team list total=%d err=%v", total, err)
	}
	if items, total, err := store.ListSessions(context.Background(), Principal{UserID: "u", TeamID: "t"}, SessionFilter{}); err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("user team list total=%d err=%v", total, err)
	}
}

func TestModelStoreTimestampBranches(t *testing.T) {
	ctx := context.Background()
	m := &fakeModel{}
	store := &modelStore{sessions: m, turns: m, realtime: m, snapshots: m}
	now := time.Now()
	if err := store.CreateSession(ctx, &Session{ID: "s", SessionID: "s", LastMessageAt: &now}); err != nil || !m.inserted {
		t.Fatalf("session timestamp=%v", err)
	}
	if err := store.CreateTurn(ctx, &Turn{TurnID: "t", SessionID: "s", StartedAt: &now, EndedAt: &now}); err != nil {
		t.Fatalf("turn timestamp=%v", err)
	}
	if err := store.CreateTurn(ctx, &Turn{TurnID: "t2", SessionID: "s"}); err != nil {
		t.Fatalf("turn no timestamp=%v", err)
	}
	if err := store.CreateRealtime(ctx, &RealtimeSession{ID: "r", RealtimeID: "r", SessionID: "s", Status: RealtimeStarting, StartedAt: &now}); err != nil {
		t.Fatalf("realtime timestamp=%v", err)
	}
	if err := store.CreateRealtimeSnapshot(ctx, &RealtimeSnapshot{ID: "snap", SnapshotID: "snap", RealtimeID: "r", SessionID: "s", SegmentIndex: 0, StartedAt: &now, Status: "initial"}); err != nil {
		t.Fatalf("snapshot=%v", err)
	}
	if err := store.CreateRealtime(ctx, &RealtimeSession{ID: "r2", RealtimeID: "r2", SessionID: "s", Status: RealtimeStarting}); err != nil {
		t.Fatalf("realtime no timestamp=%v", err)
	}
}

func TestModelStoreRealtimeTasks(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	row := maps.MapStr{"id": "id", "task_id": "t", "session_id": "s", "session_realtime_id": "r", "source": "realtime", "instruction": "do", "status": "running", "started_at": now, "ended_at": now, "reason": "", "metadata": map[string]interface{}{"x": 1}}
	m := &fakeModel{rows: []maps.MapStr{row}}
	store := &modelStore{tasks: m, realtime: m, snapshots: m}
	m.rows = nil
	if err := store.UpsertRealtimeTask(ctx, &RealtimeTask{ID: "id", TaskID: "t", SessionID: "s", Status: "running"}); err != nil {
		t.Fatalf("insert task=%v", err)
	}
	m.rows = []maps.MapStr{row}
	if err := store.UpsertRealtimeTask(ctx, &RealtimeTask{TaskID: "t", SessionID: "s", Status: "complete", EndedAt: &now}); err != nil {
		t.Fatalf("update task=%v", err)
	}
	tasks, err := store.ListRealtimeTasks(ctx, "s")
	if err != nil || len(tasks) != 1 || tasks[0].TaskID != "t" {
		t.Fatalf("tasks=%+v err=%v", tasks, err)
	}
	if err := store.UpdateRealtime(ctx, "r", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateRealtimeSnapshot(ctx, &RealtimeSnapshot{ID: "s", SnapshotID: "s", RealtimeID: "r", SessionID: "s", Status: "final", EndedAt: &now}); err != nil {
		t.Fatal(err)
	}
	if err := (&modelStore{}).UpsertRealtimeTask(ctx, &RealtimeTask{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil task=%v", err)
	}
	if _, err := (&modelStore{}).ListRealtimeTasks(ctx, "s"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil list=%v", err)
	}
}

func TestSessionFromRowSettings(t *testing.T) {
	row := maps.MapStr{"id": "i", "session_id": "s", "status": StatusRunning, "request_params": map[string]interface{}{"llm": map[string]interface{}{"model_id": "m"}, "effort": "high", "lifetime": "persist", "tool_approval": "writes", "agent": "a", "vault": map[string]interface{}{"x": 1}}}
	item := sessionFromRow(row)
	if item.Model != "m" || item.Effort != "high" || item.Lifetime != "persist" || item.Approval != "writes" || item.Agent != "a" || item.VaultGrants == nil {
		t.Fatalf("item=%+v", item)
	}
}
