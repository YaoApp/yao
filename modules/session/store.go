package session

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
)

const (
	sessionModelName = "__yao.sessions"
	turnModelName    = "__yao.session_turns"
)

type modelAPI interface {
	Find(id interface{}, param model.QueryParam) (maps.MapStr, error)
	Get(param model.QueryParam) ([]maps.MapStr, error)
	Insert(columns []string, rows [][]interface{}) error
	Update(id interface{}, row maps.MapStrAny) error
	Delete(id interface{}) error
}

type modelStore struct {
	sessions  modelAPI
	turns     modelAPI
	realtime  modelAPI
	snapshots modelAPI
	tasks     modelAPI
}

// NewModelStore builds the production store from loaded models.
func NewModelStore() Store {
	return buildModelStore(model.Exists, func(id string) modelAPI {
		return model.Select(id)
	})
}

func buildModelStore(exists func(string) bool, selectModel func(string) modelAPI) Store {
	if !exists(sessionModelName) || !exists(turnModelName) {
		return nil
	}
	sessions := selectModel(sessionModelName)
	turns := selectModel(turnModelName)
	realtime := selectModel("__yao.session_realtime")
	snapshots := selectModel("__yao.session_realtime_snapshots")
	tasks := selectModel("__yao.session_realtime_tasks")
	if sessions == nil || turns == nil {
		return nil
	}
	return &modelStore{sessions: sessions, turns: turns, realtime: realtime, snapshots: snapshots, tasks: tasks}
}

func (s *modelStore) CreateSession(ctx context.Context, item *Session) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.sessions == nil || item == nil {
		return ErrInvalid
	}
	columns := []string{
		"id", "session_id", "title", "prompt", "summary", "tags", "computer_id", "node_id",
		"workspace_id", "request_params", "status", "parent_session_id", "root_session_id",
		"forked_from_turn_id", "forked_from_message_id", "board_id", "board_column_id",
		"queue", "steering", "usage", "metadata", "__yao_created_by", "__yao_team_id",
	}
	values := []interface{}{
		item.ID, item.SessionID, item.Title, nullableString(item.Prompt), nullableString(item.Summary),
		item.Tags, nullableString(item.ComputerID), nullableString(item.NodeID),
		nullableString(item.WorkspaceID), item.RequestParams, item.Status, nullableString(item.ParentSessionID),
		nullableString(item.RootSessionID), nullableString(item.ForkedFromTurnID), nullableString(item.ForkedFromMessageID),
		nullableString(item.BoardID), nullableString(item.BoardColumnID), item.Queue, item.Steering, item.Usage,
		item.Metadata, nullableString(item.UserID), nullableString(item.TeamID),
	}
	if item.LastMessageAt != nil {
		columns = append(columns, "last_message_at")
		values = append(values, *item.LastMessageAt)
	}
	return s.sessions.Insert(columns, [][]interface{}{values})
}

func (s *modelStore) UpdateSession(ctx context.Context, sessionID string, fields map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.sessions == nil || sessionID == "" {
		return ErrInvalid
	}
	if len(fields) == 0 {
		return nil
	}
	return s.sessions.Update(sessionID, maps.MapStrAny(fields))
}

func (s *modelStore) GetSession(ctx context.Context, sessionID string) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.sessions == nil {
		return nil, ErrNotFound
	}
	row, err := s.sessions.Find(sessionID, model.QueryParam{})
	if err != nil {
		return nil, ErrNotFound
	}
	item := sessionFromRow(row)
	return &item, nil
}

func (s *modelStore) ListSessions(ctx context.Context, p Principal, filter SessionFilter) ([]*Session, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if s == nil || s.sessions == nil {
		return nil, 0, ErrInvalid
	}
	param := model.QueryParam{}
	if filter.ComputerID != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "computer_id", Value: filter.ComputerID})
	}
	if filter.Status != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "status", Value: filter.Status})
	}
	// Visibility is filtered after the query so user OR team semantics cannot
	// leak past the computer/status filters.
	param.Orders = []model.QueryOrder{{Column: "updated_at", Option: "desc"}}
	rows, err := s.sessions.Get(param)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*Session, 0, len(rows))
	for _, row := range rows {
		item := sessionFromRow(row)
		if !p.IsAdmin && item.UserID != p.UserID && (p.TeamID == "" || item.TeamID != p.TeamID) {
			continue
		}
		out = append(out, &item)
	}
	total := len(out)
	page, size := normalizedPage(filter.Page, filter.PageSize)
	start := (page - 1) * size
	if start > total {
		start = total
	}
	end := start + size
	if end > total {
		end = total
	}
	return out[start:end], total, nil
}

func (s *modelStore) DeleteSession(ctx context.Context, sessionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.sessions == nil || sessionID == "" {
		return ErrInvalid
	}
	return s.sessions.Delete(sessionID)
}

func (s *modelStore) CreateTurn(ctx context.Context, turn *Turn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.turns == nil || turn == nil {
		return ErrInvalid
	}
	columns := []string{
		"id", "turn_id", "session_id", "turn_index", "status", "input", "output", "usage", "error",
		"computer_id", "node_id", "request_params", "events", "metadata",
		"__yao_created_by", "__yao_team_id",
	}
	values := []interface{}{
		turn.ID, turn.TurnID, turn.SessionID, turn.TurnIndex, turn.Status, turn.Input, turn.Output, turn.Usage,
		nullableString(turn.Error), nullableString(turn.ComputerID), nullableString(turn.NodeID),
		turn.RequestParams, turn.Events, turn.Metadata,
		nullableString(turn.UserID), nullableString(turn.TeamID),
	}
	if turn.StartedAt != nil {
		columns = append(columns, "started_at")
		values = append(values, *turn.StartedAt)
	}
	if turn.EndedAt != nil {
		columns = append(columns, "ended_at")
		values = append(values, *turn.EndedAt)
	}
	return s.turns.Insert(columns, [][]interface{}{values})
}

func (s *modelStore) ListTurns(ctx context.Context, sessionID string, filter TurnFilter) ([]*Turn, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if s == nil || s.turns == nil || sessionID == "" {
		return nil, 0, ErrInvalid
	}
	param := model.QueryParam{
		Wheres: []model.QueryWhere{{Column: "session_id", Value: sessionID}},
		Orders: []model.QueryOrder{{Column: "turn_index", Option: "desc"}},
	}
	rows, err := s.turns.Get(param)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*Turn, 0, len(rows))
	for _, row := range rows {
		turn := turnFromRow(row)
		out = append(out, &turn)
	}
	if filter.Before != "" {
		filtered := out[:0]
		for _, turn := range out {
			if turn.TurnID == filter.Before {
				break
			}
			filtered = append(filtered, turn)
		}
		out = filtered
	}
	total := len(out)
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, total, nil
}

func (s *modelStore) GetTurn(ctx context.Context, sessionID, turnID string) (*Turn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.turns == nil || sessionID == "" || turnID == "" {
		return nil, ErrNotFound
	}
	rows, err := s.turns.Get(model.QueryParam{Wheres: []model.QueryWhere{{Column: "session_id", Value: sessionID}, {Column: "turn_id", Value: turnID}}})
	if err != nil || len(rows) == 0 {
		return nil, ErrNotFound
	}
	turn := turnFromRow(rows[0])
	return &turn, nil
}

func sessionFromRow(row maps.MapStr) Session {
	item := Session{
		ID: stringValue(row, "id"), SessionID: stringValue(row, "session_id"), Title: stringValue(row, "title"),
		Prompt: stringValue(row, "prompt"), Summary: stringValue(row, "summary"),
		ComputerID: stringValue(row, "computer_id"), NodeID: stringValue(row, "node_id"),
		WorkspaceID: stringValue(row, "workspace_id"), Status: stringValue(row, "status"),
		ParentSessionID: stringValue(row, "parent_session_id"), RootSessionID: stringValue(row, "root_session_id"),
		ForkedFromTurnID: stringValue(row, "forked_from_turn_id"), ForkedFromMessageID: stringValue(row, "forked_from_message_id"),
		BoardID: stringValue(row, "board_id"), BoardColumnID: stringValue(row, "board_column_id"),
		UserID: stringValue(row, "__yao_created_by"), TeamID: stringValue(row, "__yao_team_id"),
	}
	item.Tags = stringSlice(row["tags"])
	item.RequestParams = mapValue(row["request_params"])
	item.Queue = anySlice(row["queue"])
	item.Steering = mapValue(row["steering"])
	item.Usage = mapValue(row["usage"])
	item.Metadata = mapValue(row["metadata"])
	if value, ok := row["last_message_at"]; ok && value != nil {
		if t, ok := value.(time.Time); ok {
			item.LastMessageAt = &t
		}
	}
	if item.RequestParams != nil {
		item.Model = stringFromMap(mapValue(item.RequestParams["llm"]), "model_id")
		if item.Model == "" {
			item.Model = stringFromMap(item.RequestParams, "model")
		}
		item.Effort = stringFromMap(item.RequestParams, "effort")
		item.Lifetime = stringFromMap(item.RequestParams, "lifetime")
		item.Approval = stringFromMap(item.RequestParams, "tool_approval")
		item.Agent = stringFromMap(item.RequestParams, "agent")
		item.VaultGrants = mapValue(item.RequestParams["vault"])
	}
	item.CreatedAt = timeValue(row["created_at"])
	item.UpdatedAt = timeValue(row["updated_at"])
	return item
}

func turnFromRow(row maps.MapStr) Turn {
	turn := Turn{
		ID: stringValue(row, "id"), TurnID: stringValue(row, "turn_id"), SessionID: stringValue(row, "session_id"),
		TurnIndex: intValue(row, "turn_index"), Status: stringValue(row, "status"),
		Error: stringValue(row, "error"), ComputerID: stringValue(row, "computer_id"), NodeID: stringValue(row, "node_id"),
		UserID: stringValue(row, "__yao_created_by"), TeamID: stringValue(row, "__yao_team_id"),
	}
	turn.Input = mapValue(row["input"])
	turn.Output = mapValue(row["output"])
	turn.Usage = mapValue(row["usage"])
	turn.RequestParams = mapValue(row["request_params"])
	turn.Metadata = mapValue(row["metadata"])
	if value, ok := row["started_at"]; ok && value != nil {
		if t, ok := value.(time.Time); ok {
			turn.StartedAt = &t
		}
	}
	if value, ok := row["ended_at"]; ok && value != nil {
		if t, ok := value.(time.Time); ok {
			turn.EndedAt = &t
		}
	}
	if events, ok := row["events"]; ok {
		turn.Events = eventSlice(events)
	}
	return turn
}

func normalizedPage(page, size int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	return page, size
}
func nullableString(value string) interface{} {
	if value == "" {
		return nil
	}
	return value
}
func stringSlice(value interface{}) []string {
	switch v := value.(type) {
	case []string:
		return v
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		var out []string
		if json.Unmarshal([]byte(v), &out) == nil {
			return out
		}
	}
	return nil
}
func anySlice(value interface{}) []any {
	switch v := value.(type) {
	case []any:
		return v
	case string:
		var out []any
		if json.Unmarshal([]byte(v), &out) == nil {
			return out
		}
	}
	return nil
}
func mapValue(value interface{}) map[string]any {
	switch v := value.(type) {
	case map[string]any:
		return v
	case string:
		if v == "" {
			return nil
		}
		var out map[string]any
		if json.Unmarshal([]byte(v), &out) == nil {
			return out
		}
	}
	return nil
}
func eventSlice(value interface{}) []Event {
	if value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var out []Event
	if json.Unmarshal(raw, &out) == nil {
		return out
	}
	return nil
}
func stringFromMap(value map[string]any, key string) string {
	if value == nil {
		return ""
	}
	if v, ok := value[key].(string); ok {
		return v
	}
	return ""
}
func stringValue(row map[string]interface{}, key string) string {
	if v, ok := row[key]; ok && v != nil {
		switch t := v.(type) {
		case string:
			return t
		case []byte:
			return string(t)
		}
	}
	return ""
}
func intValue(row map[string]interface{}, key string) int {
	if v, ok := row[key]; ok {
		switch t := v.(type) {
		case int:
			return t
		case int64:
			return int(t)
		case float64:
			return int(t)
		case string:
			var out int
			fmt.Sscanf(t, "%d", &out)
			return out
		}
	}
	return 0
}
func timeValue(value interface{}) time.Time {
	if v, ok := value.(time.Time); ok {
		return v
	}
	return time.Time{}
}

func (s *modelStore) CreateRealtime(ctx context.Context, item *RealtimeSession) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.realtime == nil || item == nil {
		return ErrInvalid
	}
	columns := []string{"id", "session_realtime_id", "session_id", "computer_id", "node_id", "status", "capabilities", "request_params", "metadata"}
	values := []interface{}{item.ID, item.RealtimeID, item.SessionID, nullableString(item.ComputerID), nullableString(item.NodeID), item.Status, item.Capabilities, item.RequestParams, item.Metadata}
	if item.StartedAt != nil {
		columns = append(columns, "started_at")
		values = append(values, *item.StartedAt)
	}
	return s.realtime.Insert(columns, [][]interface{}{values})
}

func (s *modelStore) UpdateRealtime(ctx context.Context, realtimeID string, fields map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.realtime == nil || realtimeID == "" {
		return ErrInvalid
	}
	if len(fields) == 0 {
		return nil
	}
	return s.realtime.Update(realtimeID, maps.MapStrAny(fields))
}

func (s *modelStore) CreateRealtimeSnapshot(ctx context.Context, item *RealtimeSnapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.snapshots == nil || item == nil {
		return ErrInvalid
	}
	columns := []string{"id", "session_realtime_snapshot_id", "session_realtime_id", "session_id", "segment_index", "transcript", "emotion", "audio_ref", "motion_ref", "storage_type", "storage_ref", "status", "metadata"}
	values := []interface{}{item.ID, item.SnapshotID, item.RealtimeID, item.SessionID, item.SegmentIndex, nullableString(item.Transcript), item.Emotion, nullableString(item.AudioRef), nullableString(item.MotionRef), nullableString(item.StorageType), nullableString(item.StorageRef), item.Status, item.Metadata}
	if item.StartedAt != nil {
		columns = append(columns, "started_at")
		values = append(values, *item.StartedAt)
	}
	if item.EndedAt != nil {
		columns = append(columns, "ended_at")
		values = append(values, *item.EndedAt)
	}
	return s.snapshots.Insert(columns, [][]interface{}{values})
}

func (s *modelStore) UpsertRealtimeTask(ctx context.Context, item *RealtimeTask) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.tasks == nil || item == nil || item.SessionID == "" || item.TaskID == "" {
		return ErrInvalid
	}
	rows, err := s.tasks.Get(model.QueryParam{Wheres: []model.QueryWhere{{Column: "session_id", Value: item.SessionID}, {Column: "task_id", Value: item.TaskID}}, Limit: 1})
	if err != nil {
		return err
	}
	fields := maps.MapStrAny{"session_realtime_id": nullableString(item.RealtimeID), "source": nullableString(item.Source), "instruction": nullableString(item.Instruction), "status": item.Status, "reason": nullableString(item.Reason), "metadata": item.Metadata}
	if item.StartedAt != nil {
		fields["started_at"] = *item.StartedAt
	}
	if item.EndedAt != nil {
		fields["ended_at"] = *item.EndedAt
	}
	if len(rows) > 0 {
		id := stringValue(rows[0], "id")
		return s.tasks.Update(id, fields)
	}
	if item.ID == "" {
		item.ID = item.TaskID
	}
	columns := []string{"id", "task_id", "session_id", "session_realtime_id", "source", "instruction", "status", "reason", "metadata"}
	values := []interface{}{item.ID, item.TaskID, item.SessionID, nullableString(item.RealtimeID), nullableString(item.Source), nullableString(item.Instruction), item.Status, nullableString(item.Reason), item.Metadata}
	if item.StartedAt != nil {
		columns = append(columns, "started_at")
		values = append(values, *item.StartedAt)
	}
	if item.EndedAt != nil {
		columns = append(columns, "ended_at")
		values = append(values, *item.EndedAt)
	}
	return s.tasks.Insert(columns, [][]interface{}{values})
}

func (s *modelStore) ListRealtimeTasks(ctx context.Context, sessionID string) ([]*RealtimeTask, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.tasks == nil || sessionID == "" {
		return nil, ErrInvalid
	}
	rows, err := s.tasks.Get(model.QueryParam{Wheres: []model.QueryWhere{{Column: "session_id", Value: sessionID}}, Orders: []model.QueryOrder{{Column: "started_at", Option: "asc"}}})
	if err != nil {
		return nil, err
	}
	out := make([]*RealtimeTask, 0, len(rows))
	for _, row := range rows {
		item := &RealtimeTask{ID: stringValue(row, "id"), TaskID: stringValue(row, "task_id"), SessionID: stringValue(row, "session_id"), RealtimeID: stringValue(row, "session_realtime_id"), Source: stringValue(row, "source"), Instruction: stringValue(row, "instruction"), Status: stringValue(row, "status"), Reason: stringValue(row, "reason"), Metadata: mapValue(row["metadata"])}
		if t, ok := row["started_at"].(time.Time); ok {
			item.StartedAt = &t
		}
		if t, ok := row["ended_at"].(time.Time); ok {
			item.EndedAt = &t
		}
		out = append(out, item)
	}
	return out, nil
}
