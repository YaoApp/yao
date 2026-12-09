package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	taiwstypes "github.com/yaoapp/tai-golang/types"
)

type runtimeUpdater interface {
	UpdateSession(ctx context.Context, opts *taiwstypes.SessionUpdateOptions) error
}

// Service owns Session metadata/history and coordinates the Tai runtime.
type Service struct {
	store     Store
	runtime   Runtime
	now       func() time.Time
	ids       func() string
	resolve   func(context.Context, Principal, string) (string, error)
	validate  func(context.Context, Principal, string) error
	branch    func(context.Context, Principal, string, string) error
	workspace func(context.Context, Principal, string) (string, error)
	llm       func(context.Context, Principal, string, string) ([]byte, error)
	events    EventPublisher

	mu       sync.Mutex
	live     map[string]LiveSession
	turns    map[string]*Turn
	realtime map[string]*RealtimeSession
}

// NewService creates a session service.
func NewService(opts Options) *Service {
	if opts.Store == nil {
		opts.Store = NewModelStore()
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	if opts.IDs == nil {
		opts.IDs = newID
	}
	if opts.Events == nil {
		opts.Events = defaultEventPublisher{}
	}
	return &Service{
		store: opts.Store, runtime: opts.Runtime, now: opts.Now, ids: opts.IDs,
		resolve: opts.ResolveNode, validate: opts.ValidateWorkspace, branch: opts.EnsureBranch, workspace: opts.ResolveWorkspace, llm: opts.ResolveLLM,
		events: opts.Events,
		live:   map[string]LiveSession{}, turns: map[string]*Turn{}, realtime: map[string]*RealtimeSession{},
	}
}

func newID() string {
	// Internal primary keys are string(32). Keep the public "sess_" prefix
	// while staying inside the model column length.
	buf := make([]byte, 14)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("sess_%027d", time.Now().UnixNano()%1_000_000_000_000_000_000)
	}
	encoded := hex.EncodeToString(buf)
	if len(encoded) > 27 {
		encoded = encoded[:27]
	}
	return "sess_" + encoded
}

// Create creates a persisted session and opens its Tai runtime.
func (s *Service) Create(ctx context.Context, p Principal, req CreateRequest) (*Session, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.UserID) == "" {
		return nil, ErrForbidden
	}
	req.Title = strings.TrimSpace(req.Title)
	req.ComputerID = strings.TrimSpace(req.ComputerID)
	req.WorkspaceID = strings.TrimSpace(req.WorkspaceID)
	if req.ComputerID == "" || req.WorkspaceID == "" {
		return nil, fmt.Errorf("%w: computer_id and workspace_id are required", ErrInvalid)
	}
	if req.Title == "" {
		req.Title = "New Session"
	}
	now := s.now()
	nodeID, err := s.resolveNode(ctx, p, req.ComputerID)
	if err != nil {
		return nil, err
	}
	if s.validate != nil {
		if err := s.validate(ctx, p, req.WorkspaceID); err != nil {
			return nil, err
		}
	}
	sessionID := s.ids()
	remoteWorkspaceID := req.WorkspaceID
	if s.workspace != nil {
		remoteWorkspaceID, err = s.workspace(ctx, p, req.WorkspaceID)
		if err != nil {
			return nil, err
		}
	}
	item := &Session{
		ID: sessionID, SessionID: sessionID, Title: req.Title, ComputerID: req.ComputerID,
		NodeID: nodeID, WorkspaceID: req.WorkspaceID, RemoteWorkspaceID: remoteWorkspaceID, Model: req.Model, Effort: req.Effort,
		Lifetime: req.Lifetime, Approval: req.Approval, Agent: req.Agent, Status: StatusPending,
		VaultGrants: req.VaultGrants, BoardID: req.BoardID, BoardColumnID: req.ColumnID,
		RequestParams: buildRequestParams(req), Metadata: map[string]any{"runtime_status": "opening"},
		UserID: p.UserID, TeamID: p.TeamID, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateSession(ctx, item); err != nil {
		return nil, err
	}
	if s.branch != nil {
		if err := s.branch(ctx, p, item.WorkspaceID, item.SessionID); err != nil {
			_ = s.store.UpdateSession(ctx, item.SessionID, map[string]any{"status": StatusFailed, "error_message": err.Error()})
			return nil, fmt.Errorf("%w: branch: %v", ErrRuntimeUnavailable, err)
		}
	}
	live, err := s.openRuntime(ctx, p, item)
	if err != nil {
		_ = s.store.UpdateSession(ctx, item.SessionID, map[string]any{"status": StatusFailed, "error_message": err.Error()})
		item.Status = StatusFailed
		return nil, fmt.Errorf("%w: %v", ErrRuntimeUnavailable, err)
	}
	s.setLive(item.SessionID, live)
	item.Status = StatusRunning
	item.UpdatedAt = s.now()
	item.Metadata["runtime_status"] = "running"
	if err := s.store.UpdateSession(ctx, item.SessionID, map[string]any{"status": StatusRunning, "metadata": item.Metadata}); err != nil {
		return nil, err
	}
	s.publish(ctx, "session.status", sessionEventPayload(item, StatusRunning))
	return item, nil
}

func (s *Service) openRuntime(ctx context.Context, p Principal, item *Session) (LiveSession, error) {
	if s.runtime == nil {
		return nil, ErrRuntimeUnavailable
	}
	var llm []byte
	if s.llm != nil {
		resolved, err := s.llm(ctx, p, item.Model, item.Effort)
		if err != nil {
			return nil, err
		}
		llm = resolved
	}
	req := &taiwstypes.SessionRequest{
		WorkspaceID: item.RemoteWorkspaceID, Runtime: taiwstypes.RuntimeTai, Isolation: "host",
		LLM: llm, Metadata: map[string]string{"session_id": item.SessionID},
	}
	return s.runtime.OpenSession(ctx, item.NodeID, item.SessionID, req, p)
}

func buildRequestParams(req CreateRequest) map[string]any {
	params := map[string]any{}
	if req.Model != "" {
		params["llm"] = map[string]any{"role": "default", "model_id": req.Model}
	}
	if req.Effort != "" {
		params["effort"] = req.Effort
	}
	if req.Lifetime != "" {
		params["lifetime"] = req.Lifetime
	}
	if req.Approval != "" {
		params["tool_approval"] = req.Approval
	}
	if req.Agent != "" {
		params["agent"] = req.Agent
	}
	if req.VaultGrants != nil {
		params["vault"] = req.VaultGrants
	}
	return params
}

// Get returns a visible session.
func (s *Service) Get(ctx context.Context, p Principal, sessionID string) (*Session, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	item, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !canAccess(p, item) {
		return nil, ErrForbidden
	}
	return item, nil
}

// List returns the caller's sessions.
func (s *Service) List(ctx context.Context, p Principal, filter SessionFilter) ([]*Session, int, error) {
	if err := s.ready(); err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(p.UserID) == "" && !p.IsAdmin {
		return nil, 0, ErrForbidden
	}
	return s.store.ListSessions(ctx, p, filter)
}

// Update changes Yao-owned session metadata and, when safe, live runtime settings.
func (s *Service) Update(ctx context.Context, p Principal, sessionID string, req UpdateRequest) (*Session, error) {
	item, err := s.Get(ctx, p, sessionID)
	if err != nil {
		return nil, err
	}
	active := item.Status == StatusRunning || item.Status == StatusWaiting || item.Status == StatusPending
	restrictedChange := req.Lifetime != nil || req.Approval != nil || req.Agent != nil
	if active && restrictedChange {
		return nil, fmt.Errorf("%w: lifetime, approval and agent can only be changed while the session is idle", ErrConflict)
	}
	fields := map[string]any{}
	requestParams := item.RequestParams
	if requestParams == nil {
		requestParams = map[string]any{}
	}
	if req.Title != nil {
		if strings.TrimSpace(*req.Title) == "" {
			return nil, fmt.Errorf("%w: title is required", ErrInvalid)
		}
		fields["title"] = strings.TrimSpace(*req.Title)
		item.Title = strings.TrimSpace(*req.Title)
	}
	if req.Model != nil {
		model := strings.TrimSpace(*req.Model)
		if model == "" {
			return nil, fmt.Errorf("%w: model is required", ErrInvalid)
		}
		llmParams := mapValue(requestParams["llm"])
		if llmParams == nil {
			llmParams = map[string]any{}
		}
		llmParams["model_id"] = model
		requestParams["llm"] = llmParams
		item.Model = model
		fields["request_params"] = requestParams
	}
	if req.Effort != nil {
		requestParams["effort"] = *req.Effort
		item.Effort = *req.Effort
		fields["request_params"] = requestParams
	}
	if active && (req.Model != nil || req.Effort != nil) {
		if err := s.applyRuntimeLLM(ctx, p, item, item.Model, item.Effort); err != nil {
			return nil, err
		}
	}
	if req.Lifetime != nil {
		requestParams["lifetime"] = *req.Lifetime
		item.Lifetime = *req.Lifetime
		fields["request_params"] = requestParams
	}
	if req.Approval != nil {
		requestParams["tool_approval"] = *req.Approval
		item.Approval = *req.Approval
		fields["request_params"] = requestParams
	}
	if req.Agent != nil {
		requestParams["agent"] = *req.Agent
		item.Agent = *req.Agent
		fields["request_params"] = requestParams
	}
	if req.BoardID != nil {
		fields["board_id"] = nullableString(*req.BoardID)
		item.BoardID = *req.BoardID
	}
	if req.ColumnID != nil {
		fields["board_column_id"] = nullableString(*req.ColumnID)
		item.BoardColumnID = *req.ColumnID
	}
	if req.RequestParams != nil {
		item.RequestParams = mergeMap(item.RequestParams, req.RequestParams)
		fields["request_params"] = item.RequestParams
	}
	if req.VaultGrants != nil {
		item.VaultGrants = req.VaultGrants
		item.RequestParams = mergeMap(item.RequestParams, map[string]any{"vault": req.VaultGrants})
		fields["request_params"] = item.RequestParams
		fields["metadata"] = mergeMap(item.Metadata, map[string]any{"vault_grants": req.VaultGrants})
	}
	if req.Metadata != nil {
		item.Metadata = mergeMap(item.Metadata, req.Metadata)
		fields["metadata"] = item.Metadata
	}
	if len(fields) == 0 {
		return item, nil
	}
	fields["updated_at"] = s.now()
	if err := s.store.UpdateSession(ctx, sessionID, fields); err != nil {
		return nil, err
	}
	item.UpdatedAt = s.now()
	s.publish(ctx, "session.status", sessionEventPayload(item, item.Status))
	return item, nil
}

func (s *Service) applyRuntimeLLM(ctx context.Context, p Principal, item *Session, model, effort string) error {
	live, ok := s.Live(item.SessionID)
	if !ok {
		return nil
	}
	updater, ok := live.(runtimeUpdater)
	if !ok || s.llm == nil {
		return nil
	}
	raw, err := s.llm(ctx, p, model, effort)
	if err != nil {
		return err
	}
	payload := taiwstypes.SessionUpdateOptions{LLM: (*json.RawMessage)(&raw)}
	return updater.UpdateSession(ctx, &payload)
}

func stringValueOr(base string, value *string) string {
	if value != nil {
		return *value
	}
	return base
}

// Delete closes the Tai runtime and removes Yao metadata.
func (s *Service) Delete(ctx context.Context, p Principal, sessionID string) error {
	if _, err := s.Get(ctx, p, sessionID); err != nil {
		return err
	}
	s.mu.Lock()
	live := s.live[sessionID]
	delete(s.live, sessionID)
	delete(s.turns, sessionID)
	delete(s.realtime, sessionID)
	s.mu.Unlock()
	if live != nil {
		_ = live.Close(ctx)
	}
	if s.runtime != nil {
		_ = s.runtime.CloseSession(ctx, "", sessionID)
	}
	item, _ := s.store.GetSession(ctx, sessionID)
	if err := s.store.DeleteSession(ctx, sessionID); err != nil {
		return err
	}
	if item != nil {
		s.publish(ctx, "session.closed", sessionEventPayload(item, StatusArchived))
	}
	return nil
}

// Resume reopens a disconnected session.
func (s *Service) Resume(ctx context.Context, p Principal, sessionID string) (*Session, error) {
	item, err := s.Get(ctx, p, sessionID)
	if err != nil {
		return nil, err
	}
	if item.Status != StatusRunning && item.Status != StatusPending && item.Status != StatusWaiting {
		return nil, fmt.Errorf("%w: session is not resumable", ErrConflict)
	}
	if item.Status == StatusRunning {
		runtimeStatus, _ := item.Metadata["runtime_status"].(string)
		if runtimeStatus != "disconnected" && runtimeStatus != "recovery_gap" {
			return nil, fmt.Errorf("%w: session is not disconnected", ErrConflict)
		}
	}
	if item.Metadata == nil {
		item.Metadata = map[string]any{}
	}
	if s.runtime == nil {
		return nil, ErrRuntimeUnavailable
	}
	live, err := s.runtime.ResumeSession(ctx, item.NodeID, sessionID, 0, 0, p)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRuntimeUnavailable, err)
	}
	s.setLive(sessionID, live)
	item.Metadata["runtime_status"] = "running"
	if err := s.store.UpdateSession(ctx, sessionID, map[string]any{"metadata": item.Metadata}); err != nil {
		return nil, err
	}
	s.publish(ctx, "session.status", sessionEventPayload(item, item.Status))
	return item, nil
}

// BeginTurn creates an in-memory running turn.
func (s *Service) BeginTurn(ctx context.Context, p Principal, sessionID string, input map[string]any) (*Turn, error) {
	item, err := s.Get(ctx, p, sessionID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turns[sessionID] != nil {
		return nil, fmt.Errorf("%w: turn in progress", ErrConflict)
	}
	_, total, err := s.store.ListTurns(ctx, sessionID, TurnFilter{Limit: 1})
	if err != nil {
		return nil, err
	}
	now := s.now()
	turn := &Turn{ID: s.ids(), TurnID: s.ids(), SessionID: sessionID, TurnIndex: total, Status: TurnStatusRunning, Input: input,
		ComputerID: item.ComputerID, NodeID: item.NodeID, StartedAt: &now, Events: []Event{}, UserID: p.UserID, TeamID: p.TeamID}
	s.turns[sessionID] = turn
	return turn, nil
}

// AppendEvent appends an ACP event to the active turn in memory.
func (s *Service) AppendEvent(sessionID string, event Event) error {
	if s == nil {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := s.turns[sessionID]
	if turn == nil {
		return ErrNotFound
	}
	turn.Events = append(turn.Events, event)
	return nil
}

// FinishTurn persists a terminal turn and updates the session projection.
func (s *Service) FinishTurn(ctx context.Context, p Principal, sessionID, status string, output, usage map[string]any, errText string) (*Turn, error) {
	if !isTerminalTurn(status) {
		return nil, fmt.Errorf("%w: invalid terminal status", ErrInvalid)
	}
	item, err := s.Get(ctx, p, sessionID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	turn := s.turns[sessionID]
	delete(s.turns, sessionID)
	s.mu.Unlock()
	if turn == nil {
		return nil, ErrNotFound
	}
	now := s.now()
	turn.Status = status
	turn.Output = output
	turn.Usage = usage
	turn.Error = errText
	turn.EndedAt = &now
	if err := s.store.CreateTurn(ctx, turn); err != nil {
		return nil, err
	}
	fields := map[string]any{"last_message_at": now, "updated_at": now, "status": sessionStatusForTurn(status), "usage": mergeMap(item.Usage, usage)}
	if err := s.store.UpdateSession(ctx, sessionID, fields); err != nil {
		return nil, err
	}
	item.Status = sessionStatusForTurn(status)
	s.publish(ctx, "session.status", sessionEventPayload(item, item.Status))
	return turn, nil
}

// ActiveTurn returns the in-memory turn.
func (s *Service) ActiveTurn(sessionID string) *Turn {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turns[sessionID]
}

// Live returns the live Tai session.
func (s *Service) Live(sessionID string) (LiveSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	live, ok := s.live[sessionID]
	return live, ok
}

func (s *Service) setLive(sessionID string, live LiveSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[sessionID] = live
}

func (s *Service) publish(ctx context.Context, eventType string, payload any) {
	if s == nil || s.events == nil {
		return
	}
	s.events.Publish(ctx, eventType, payload)
}

func (s *Service) ready() error {
	if s == nil || s.store == nil {
		return fmt.Errorf("%w: store is not configured", ErrInvalid)
	}
	return nil
}
func (s *Service) resolveNode(ctx context.Context, p Principal, computerID string) (string, error) {
	if s.resolve == nil {
		return "", fmt.Errorf("%w: node resolver is not configured", ErrRuntimeUnavailable)
	}
	return s.resolve(ctx, p, computerID)
}
func canAccess(p Principal, item *Session) bool {
	if p.IsAdmin || item.UserID == p.UserID {
		return true
	}
	if p.TeamID != "" && item.TeamID == p.TeamID {
		return true
	}
	return false
}
func isTerminalTurn(status string) bool {
	return status == TurnStatusCompleted || status == TurnStatusFailed || status == TurnStatusCancelled
}
func sessionStatusForTurn(status string) string {
	switch status {
	case TurnStatusCompleted:
		return StatusCompleted
	case TurnStatusFailed:
		return StatusFailed
	case TurnStatusCancelled:
		return StatusCancelled
	}
	return StatusRunning
}
func mergeMap(base, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// ListTurns returns a session's completed turn history.
func (s *Service) ListTurns(ctx context.Context, sessionID string, filter TurnFilter) ([]*Turn, int, error) {
	if err := s.ready(); err != nil {
		return nil, 0, err
	}
	turns, total, err := s.store.ListTurns(ctx, sessionID, filter)
	if err != nil {
		return nil, 0, err
	}
	if filter.IncludeRunning {
		if active := s.ActiveTurn(sessionID); active != nil {
			turns = append([]*Turn{active}, turns...)
			total++
		}
	}
	return turns, total, nil
}

// GetTurn returns one completed turn.
func (s *Service) GetTurn(ctx context.Context, sessionID, turnID string) (*Turn, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	return s.store.GetTurn(ctx, sessionID, turnID)
}

// MessagePage is a page of projected session messages.
type MessagePage struct {
	Messages   []map[string]any
	HasMore    bool
	NextBefore string
	LastSeq    uint64
}

// Messages projects terminal turn events into a simple message list.
func (s *Service) Messages(ctx context.Context, sessionID string, limit int, before string) ([]map[string]any, error) {
	page, err := s.MessagesPage(ctx, sessionID, limit, before)
	if err != nil {
		return nil, err
	}
	return page.Messages, nil
}

// MessagesPage projects terminal turn events and returns pagination metadata.
func (s *Service) MessagesPage(ctx context.Context, sessionID string, limit int, before string) (*MessagePage, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	turns, total, err := s.store.ListTurns(ctx, sessionID, TurnFilter{Before: before, Limit: limit})
	if err != nil {
		return nil, err
	}
	type message struct {
		id, kind, text string
		data           map[string]any
	}
	messages := []*message{}
	byID := map[string]*message{}
	lastSeq := uint64(0)
	for _, turn := range turns {
		for _, event := range turn.Events {
			if event.Seq > lastSeq {
				lastSeq = event.Seq
			}
			switch event.Kind {
			case "agent_message_chunk", "user_message_chunk":
				id, _ := event.Data["messageId"].(string)
				content, _ := event.Data["content"].(map[string]any)
				text, _ := content["text"].(string)
				item := byID[id]
				if item == nil {
					item = &message{id: id, kind: strings.TrimSuffix(event.Kind, "_chunk"), data: map[string]any{"turn_id": turn.TurnID, "messageId": id}}
					byID[id] = item
					messages = append(messages, item)
				}
				item.text += text
			case "agent_message", "user_message":
				id, _ := event.Data["messageId"].(string)
				item := byID[id]
				if item == nil {
					item = &message{id: id, kind: event.Kind, data: map[string]any{"turn_id": turn.TurnID, "messageId": id}}
					byID[id] = item
					messages = append(messages, item)
				}
				if content, ok := event.Data["content"].([]any); ok {
					var text strings.Builder
					for _, raw := range content {
						if block, ok := raw.(map[string]any); ok {
							if t, ok := block["text"].(string); ok {
								text.WriteString(t)
							}
						}
					}
					item.text = text.String()
				}
			}
		}
	}
	out := make([]map[string]any, 0, len(messages))
	for _, item := range messages {
		data := map[string]any{}
		for k, v := range item.data {
			data[k] = v
		}
		data["kind"] = item.kind
		if item.text != "" {
			data["text"] = item.text
		}
		if item.id != "" {
			data["message_id"] = item.id
		}
		out = append(out, data)
	}
	page := &MessagePage{Messages: out, LastSeq: lastSeq, HasMore: total > len(turns)}
	if page.HasMore && len(turns) > 0 {
		page.NextBefore = turns[len(turns)-1].TurnID
	}
	return page, nil
}

// StartRealtime records a realtime lifecycle for a session.
func (s *Service) StartRealtime(ctx context.Context, p Principal, sessionID string, params map[string]any) (*RealtimeSession, error) {
	item, err := s.Get(ctx, p, sessionID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	_, active := s.realtime[sessionID]
	s.mu.Unlock()
	if active {
		return nil, fmt.Errorf("%w: realtime is already active", ErrConflict)
	}
	now := s.now()
	params = sanitizeRealtimeParams(params)
	realtime := &RealtimeSession{
		ID: s.ids(), RealtimeID: s.ids(), SessionID: sessionID, ComputerID: item.ComputerID,
		NodeID: item.NodeID, Status: RealtimeStarting, RequestParams: params,
		StartedAt: &now, Metadata: map[string]any{"session_id": sessionID},
	}
	if err := s.store.CreateRealtime(ctx, realtime); err != nil {
		return nil, err
	}
	_ = s.store.CreateRealtimeSnapshot(ctx, &RealtimeSnapshot{
		ID: s.ids(), SnapshotID: s.ids(), RealtimeID: realtime.RealtimeID, SessionID: sessionID,
		SegmentIndex: 0, StartedAt: &now, Status: "initial",
	})
	s.mu.Lock()
	s.realtime[sessionID] = realtime
	s.mu.Unlock()
	return realtime, nil
}

// FinishRealtime updates the realtime lifecycle status.
func (s *Service) FinishRealtime(ctx context.Context, realtimeID, status string, capabilities map[string]any) error {
	fields := map[string]any{"status": status, "ended_at": s.now()}
	if capabilities != nil {
		fields["capabilities"] = capabilities
	}
	return s.store.UpdateRealtime(ctx, realtimeID, fields)
}

// FinishRealtimeBySession updates the active realtime record for a session.
func (s *Service) FinishRealtimeBySession(ctx context.Context, sessionID, status string) error {
	return s.CompleteRealtime(ctx, sessionID, status, "", nil, nil, nil)
}

// ActivateRealtime marks the active realtime record as started and records
// the capabilities/channel metadata returned by Tai.
func (s *Service) ActivateRealtime(ctx context.Context, sessionID string, capabilities, metadata map[string]any) error {
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["session_id"] = sessionID
	return s.updateRealtimeBySession(ctx, sessionID, map[string]any{
		"status": RealtimeActive, "capabilities": capabilities, "metadata": metadata,
	})
}

// CompleteRealtime records a terminal realtime state and writes a final
// transcript/emotion snapshot.
func (s *Service) CompleteRealtime(ctx context.Context, sessionID, status, transcript string, emotion, capabilities, metadata map[string]any) error {
	s.mu.Lock()
	realtime := s.realtime[sessionID]
	delete(s.realtime, sessionID)
	s.mu.Unlock()
	if realtime == nil {
		return ErrNotFound
	}
	now := s.now()
	fields := map[string]any{"status": status, "ended_at": now, "last_flush_at": now}
	if capabilities != nil {
		fields["capabilities"] = capabilities
	}
	if metadata != nil {
		fields["metadata"] = metadata
	}
	if err := s.store.UpdateRealtime(ctx, realtime.ID, fields); err != nil {
		return err
	}
	if s.store != nil {
		_ = s.store.CreateRealtimeSnapshot(ctx, &RealtimeSnapshot{
			ID: s.ids(), SnapshotID: s.ids(), RealtimeID: realtime.RealtimeID, SessionID: sessionID,
			SegmentIndex: 1, StartedAt: &now, EndedAt: &now, Transcript: transcript, Emotion: emotion,
			Status: "final", Metadata: mergeMap(metadata, map[string]any{"realtime_status": status}),
		})
	}
	return nil
}

func (s *Service) updateRealtimeBySession(ctx context.Context, sessionID string, fields map[string]any) error {
	s.mu.Lock()
	realtime := s.realtime[sessionID]
	s.mu.Unlock()
	if realtime == nil {
		return ErrNotFound
	}
	return s.store.UpdateRealtime(ctx, realtime.ID, fields)
}

// sanitizeRealtimeParams removes server-injected secrets before persistence.
func sanitizeRealtimeParams(params map[string]any) map[string]any {
	if params == nil {
		return nil
	}
	out := make(map[string]any, len(params))
	for key, value := range params {
		switch key {
		case "api_key", "key", "authorization", "Authorization":
			continue
		}
		switch v := value.(type) {
		case map[string]any:
			out[key] = sanitizeRealtimeParams(v)
		case []any:
			items := make([]any, 0, len(v))
			for _, item := range v {
				if child, ok := item.(map[string]any); ok {
					items = append(items, sanitizeRealtimeParams(child))
				} else {
					items = append(items, item)
				}
			}
			out[key] = items
		default:
			out[key] = value
		}
	}
	return out
}

// UpdateTitle applies a title reported by the agent session_info_update event.
func (s *Service) UpdateTitle(ctx context.Context, sessionID, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil
	}
	return s.store.UpdateSession(ctx, sessionID, map[string]any{"title": title, "updated_at": s.now()})
}

// Now returns the service clock.
func (s *Service) Now() time.Time { return s.now() }

// UpsertRealtimeTask stores/updates a realtime task card.
func (s *Service) UpsertRealtimeTask(ctx context.Context, p Principal, sessionID string, task RealtimeTask) error {
	if _, err := s.Get(ctx, p, sessionID); err != nil {
		return err
	}
	s.mu.Lock()
	realtime := s.realtime[sessionID]
	s.mu.Unlock()
	if realtime != nil && task.RealtimeID == "" {
		task.RealtimeID = realtime.RealtimeID
	}
	if task.Status == "" {
		task.Status = "pending"
	}
	if task.ID == "" {
		task.ID = s.ids()
	}
	return s.store.UpsertRealtimeTask(ctx, &task)
}

// ListRealtimeTasks returns realtime task cards for a session.
func (s *Service) ListRealtimeTasks(ctx context.Context, p Principal, sessionID string) ([]*RealtimeTask, error) {
	if _, err := s.Get(ctx, p, sessionID); err != nil {
		return nil, err
	}
	return s.store.ListRealtimeTasks(ctx, sessionID)
}
