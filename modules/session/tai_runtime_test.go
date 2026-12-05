package session

import (
	"context"
	"errors"
	"testing"

	taiwstypes "github.com/yaoapp/tai-golang/types"
)

type fakeRemoteNode struct {
	taiwstypes.RemoteNode
	online    bool
	openErr   error
	resumeErr error
	opened    int
	resumed   int
}

func (f *fakeRemoteNode) Online() bool { return f.online }
func (f *fakeRemoteNode) OpenSession(context.Context, *taiwstypes.SessionOpenRequest) (taiwstypes.Session, error) {
	f.opened++
	if f.openErr != nil {
		return nil, f.openErr
	}
	return &fakeTaiSession{}, nil
}
func (f *fakeRemoteNode) ResumeSession(context.Context, *taiwstypes.ResumeSessionRequest) (taiwstypes.Session, error) {
	f.resumed++
	if f.resumeErr != nil {
		return nil, f.resumeErr
	}
	return &fakeTaiSession{}, nil
}

type fakeTaiSession struct{ taiwstypes.Session }

func (f *fakeTaiSession) ID() string                       { return "sess" }
func (f *fakeTaiSession) Status() taiwstypes.SessionStatus { return taiwstypes.SessionRunning }

type fakeNodeProvider struct {
	node taiwstypes.RemoteNode
	ok   bool
}

func (f fakeNodeProvider) Node(string) (taiwstypes.RemoteNode, bool) { return f.node, f.ok }

func TestTaiRuntimeOpenResumeClose(t *testing.T) {
	ctx := context.Background()
	if _, err := (&TaiRuntime{}).node("x"); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("nil err=%v", err)
	}
	rt := NewTaiRuntimeWithProvider(fakeNodeProvider{})
	if _, err := rt.OpenSession(ctx, "x", "s", &taiwstypes.SessionRequest{}, Principal{}); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("missing node err=%v", err)
	}
	node := &fakeRemoteNode{online: false}
	rt = NewTaiRuntimeWithProvider(fakeNodeProvider{node: node, ok: true})
	if _, err := rt.OpenSession(ctx, "x", "s", &taiwstypes.SessionRequest{}, Principal{}); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("offline err=%v", err)
	}
	node.online = true
	if live, err := rt.OpenSession(ctx, "x", "s", &taiwstypes.SessionRequest{}, Principal{}); err != nil || live.ID() != "sess" {
		t.Fatalf("open live=%v err=%v", live, err)
	}
	if _, err := rt.ResumeSession(ctx, "x", "s", 1, 2, Principal{}); err != nil {
		t.Fatal(err)
	}
	if err := rt.CloseSession(ctx, "x", "s"); err != nil {
		t.Fatal(err)
	}
	node.openErr = errors.New("open")
	if _, err := rt.OpenSession(ctx, "x", "s", &taiwstypes.SessionRequest{}, Principal{}); err == nil {
		t.Fatal("open error expected")
	}
	node.resumeErr = errors.New("resume")
	if _, err := rt.ResumeSession(ctx, "x", "s", 0, 0, Principal{}); err == nil {
		t.Fatal("resume error expected")
	}
	if NewTaiRuntime() == nil {
		t.Fatal("default runtime")
	}
}

func TestServiceLiveAndDefaultOptions(t *testing.T) {
	svc := NewService(Options{})
	if svc == nil || svc.now().IsZero() || svc.ids() == "" {
		t.Fatal("defaults")
	}
	store := newFakeStore()
	rt := &fakeRuntime{live: &fakeLive{}}
	svc = newTestService(store, rt)
	item, _ := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	if live, ok := svc.Live(item.SessionID); !ok || live == nil {
		t.Fatal("live missing")
	}
	if live, ok := svc.Live("missing"); ok || live != nil {
		t.Fatal("unexpected live")
	}
	if _, _, err := svc.ListTurns(context.Background(), "x", TurnFilter{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetTurn(context.Background(), "x", "y"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get turn err=%v", err)
	}
}

func TestSessionStatusForTurn(t *testing.T) {
	if sessionStatusForTurn(TurnStatusCompleted) != StatusCompleted || sessionStatusForTurn(TurnStatusFailed) != StatusFailed || sessionStatusForTurn(TurnStatusCancelled) != StatusCancelled || sessionStatusForTurn("x") != StatusRunning {
		t.Fatal("status mapping")
	}
	if newID() == "" {
		t.Fatal("id")
	}
}

func TestSessionNilAndHelperBranches(t *testing.T) {
	if NewModelStore() != nil {
		t.Fatal("model store should be nil without models")
	}
	if _, ok := (registryNodes{}).Node("x"); ok {
		t.Fatal("default node registry should be empty")
	}
	ctx := context.Background()
	if err := (&modelStore{}).CreateSession(ctx, &Session{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil create=%v", err)
	}
	if err := (&modelStore{}).UpdateSession(ctx, "x", map[string]any{"a": 1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil update=%v", err)
	}
	if _, err := (&modelStore{}).GetSession(ctx, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nil get=%v", err)
	}
	if _, _, err := (&modelStore{}).ListSessions(ctx, Principal{}, SessionFilter{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil list=%v", err)
	}
	if err := (&modelStore{}).DeleteSession(ctx, "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil delete=%v", err)
	}
	if err := (&modelStore{}).CreateTurn(ctx, &Turn{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil turn=%v", err)
	}
	if _, _, err := (&modelStore{}).ListTurns(ctx, "x", TurnFilter{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil turns=%v", err)
	}
	if _, err := (&modelStore{}).GetTurn(ctx, "x", "y"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nil get turn=%v", err)
	}
	svc := newTestService(newFakeStore(), &fakeRuntime{live: &fakeLive{}})
	svc.resolve = nil
	if _, err := svc.Create(ctx, Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"}); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("resolve nil=%v", err)
	}
	var nilSvc *Service
	if _, _, err := nilSvc.ListTurns(ctx, "x", TurnFilter{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil turns svc=%v", err)
	}
	if _, err := nilSvc.GetTurn(ctx, "x", "y"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil get turn svc=%v", err)
	}
	if _, err := nilSvc.Messages(ctx, "x", 1, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil messages svc=%v", err)
	}
	if err := nilSvc.AppendEvent("x", Event{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nil append=%v", err)
	}
	if nilSvc.ActiveTurn("x") != nil {
		t.Fatal("nil active")
	}
}

func TestRemainingSessionBranches(t *testing.T) {
	p := CreateRequest{Model: "m", Effort: "e", Lifetime: "stop", Approval: "writes", Agent: "a", VaultGrants: map[string]any{"g": 1}}
	params := buildRequestParams(p)
	if params["llm"] == nil || params["effort"] != "e" || params["lifetime"] != "stop" || params["tool_approval"] != "writes" || params["agent"] != "a" || params["vault"] == nil {
		t.Fatalf("params=%+v", params)
	}
	store := newFakeStore()
	svc := newTestService(store, &fakeRuntime{live: &fakeLive{}})
	item, _ := svc.Create(context.Background(), Principal{UserID: "u"}, CreateRequest{ComputerID: "c", WorkspaceID: "w"})
	nilRuntime := NewService(Options{Store: store, ResolveNode: func(context.Context, Principal, string) (string, error) { return "n", nil }})
	if _, err := nilRuntime.openRuntime(context.Background(), Principal{UserID: "u"}, item); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("open nil runtime=%v", err)
	}
	if items, total, err := svc.List(context.Background(), Principal{IsAdmin: true}, SessionFilter{}); err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("admin list %d err=%v", total, err)
	}
	item.Status = StatusFailed
	store.sessions[item.SessionID].Status = StatusFailed
	if _, err := svc.Resume(context.Background(), Principal{UserID: "u"}, item.SessionID); !errors.Is(err, ErrConflict) {
		t.Fatalf("resume failed status=%v", err)
	}
	if stringFromMap(nil, "x") != "" || stringFromMap(map[string]any{"x": 1}, "x") != "" {
		t.Fatal("stringFromMap")
	}
	if intValue(map[string]interface{}{"x": int64(3)}, "x") != 3 || intValue(map[string]interface{}{"x": float64(3)}, "x") != 3 || intValue(map[string]interface{}{}, "x") != 0 {
		t.Fatal("intValue")
	}
	if anySlice("bad") != nil || eventSlice(123) != nil {
		t.Fatal("bad slices")
	}
	tr := NewTaiRuntimeWithProvider(fakeNodeProvider{node: &fakeRemoteNode{online: true}, ok: true})
	if _, err := tr.OpenSession(context.Background(), "n", "s", nil, Principal{}); err != nil {
		t.Fatal(err)
	}
}
