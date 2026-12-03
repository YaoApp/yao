package approval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
)

const (
	flowModelName    = "__yao.approval_flows"
	requestModelName = "__yao.approval_requests"
)

type storeModel interface {
	Get(model.QueryParam) ([]maps.MapStr, error)
	Find(interface{}, model.QueryParam) (maps.MapStr, error)
	Insert([]string, [][]interface{}) error
	Update(interface{}, maps.MapStrAny) error
	UpdateWhere(model.QueryParam, maps.MapStrAny) (int, error)
	Delete(interface{}) error
}

type flowModelStore struct {
	model storeModel
	locks sync.Map
}

type requestModelStore struct{ model storeModel }

// NewModelFlowStore returns the production flow store.
func NewModelFlowStore() FlowStore {
	if !model.Exists(flowModelName) {
		return nil
	}
	m := model.Select(flowModelName)
	if m == nil {
		return nil
	}
	return &flowModelStore{model: m}
}

// NewModelRequestStore returns the production request store.
func NewModelRequestStore() RequestStore {
	if !model.Exists(requestModelName) {
		return nil
	}
	m := model.Select(requestModelName)
	if m == nil {
		return nil
	}
	return &requestModelStore{model: m}
}

func (s *flowModelStore) ResolveActive(ctx context.Context, key FlowKey, teamID string) (*Flow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.model == nil {
		return nil, fmt.Errorf("%w: approval_flows model is unavailable", ErrFlowInvalid)
	}
	if teamID != "" {
		flow, err := s.queryActive(key, ScopeTeam, teamID)
		if err != nil {
			return nil, err
		}
		if flow != nil {
			return flow, nil
		}
	}
	flow, err := s.queryActive(key, ScopeSystem, "")
	if err != nil {
		return nil, err
	}
	if flow == nil {
		return nil, ErrFlowNotFound
	}
	return flow, nil
}

func (s *flowModelStore) queryActive(key FlowKey, scope, teamID string) (*Flow, error) {
	param := model.QueryParam{
		Wheres: []model.QueryWhere{
			{Column: "target_type", Value: key.TargetType},
			{Column: "request_type", Value: key.RequestType},
			{Column: "action", Value: key.Action},
			{Column: "scope", Value: scope},
			{Column: "status", Value: FlowStatusActive},
		},
		Orders: []model.QueryOrder{{Column: "version", Option: "desc"}},
		Limit:  20,
	}
	rows, err := s.model.Get(param)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		flow := flowFromRow(row)
		if flow.TeamID != teamID {
			continue
		}
		return &flow, nil
	}
	return nil, nil
}

func (s *flowModelStore) Activate(ctx context.Context, flow *Flow) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.model == nil {
		return fmt.Errorf("%w: approval_flows model is unavailable", ErrFlowInvalid)
	}
	if flow == nil {
		return fmt.Errorf("%w: flow is nil", ErrFlowInvalid)
	}
	NormalizeFlow(flow)
	unlock := s.lockFlow(flow)
	defer unlock()
	if err := ValidateFlow(flow); err != nil {
		return err
	}
	if flow.ID == "" {
		flow.ID = NewFlowID()
	}
	flow.Status = FlowStatusActive
	key := flowActiveKey(flow.Slug, flow.Scope, flow.TeamID)
	old, err := s.queryActive(FlowKey{TargetType: flow.TargetType, RequestType: flow.RequestType, Action: flow.Action}, flow.Scope, flow.TeamID)
	if err != nil {
		return err
	}
	archived := false
	if old != nil && old.ID != "" {
		affected, err := s.model.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{
			{Column: "id", Value: old.ID},
			{Column: "status", Value: FlowStatusActive},
		}}, maps.MapStrAny{"status": FlowStatusArchived, "active_key": nil})
		if err != nil {
			return err
		}
		archived = affected > 0
	}
	columns := []string{"id", "slug", "name", "description", "version", "status", "target_type", "request_type", "action", "scope", "team_id", "active_key", "steps", "expires_in", "metadata"}
	values := [][]interface{}{{
		flow.ID, flow.Slug, flow.Name, flow.Description, flow.Version, flow.Status,
		flow.TargetType, flow.RequestType, flow.Action, flow.Scope, flow.TeamID,
		key, flow.Steps, nullableInt(flow.ExpiresIn), flow.Metadata,
	}}
	if err := s.model.Insert(columns, values); err != nil {
		if archived && old != nil {
			if _, restoreErr := s.model.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{{Column: "id", Value: old.ID}}}, maps.MapStrAny{"status": FlowStatusActive, "active_key": flowActiveKey(old.Slug, old.Scope, old.TeamID)}); restoreErr != nil {
				return fmt.Errorf("%w (restore previous active flow failed: %v)", err, restoreErr)
			}
		}
		return err
	}
	return nil
}

func (s *flowModelStore) lockFlow(flow *Flow) func() {
	if s == nil || flow == nil {
		return func() {}
	}
	key := flowActiveKey(flow.Slug, flow.Scope, flow.TeamID)
	value, _ := s.locks.LoadOrStore(key, &sync.Mutex{})
	mutex := value.(*sync.Mutex)
	mutex.Lock()
	return mutex.Unlock
}

func flowFromRow(row map[string]interface{}) Flow {
	flow := Flow{
		ID:          stringField(row, "id"),
		Slug:        stringField(row, "slug"),
		Name:        stringField(row, "name"),
		Description: stringField(row, "description"),
		Version:     intField(row, "version"),
		Status:      stringField(row, "status"),
		TargetType:  stringField(row, "target_type"),
		RequestType: stringField(row, "request_type"),
		Action:      stringField(row, "action"),
		Scope:       stringField(row, "scope"),
		TeamID:      stringField(row, "team_id"),
		ExpiresIn:   intPtrField(row, "expires_in"),
	}
	_ = decodeJSON(row["steps"], &flow.Steps)
	flow.Metadata = mapField(row["metadata"])
	return flow
}

func (s *requestModelStore) Create(ctx context.Context, task *ApprovalRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.model == nil {
		return fmt.Errorf("%w: approval_requests model is unavailable", ErrInvalid)
	}
	if task == nil {
		return fmt.Errorf("%w: request is nil", ErrInvalid)
	}
	columns := []string{"id", "target_type", "target_id", "request_type", "action", "status", "requested_by", "session_id", "bot_id", "team_id", "current_step", "current_approvers", "flow", "history", "payload", "flow_id", "flow_slug", "flow_version", "revision", "expires_at", "decided_at", "decided_by", "finalizing_at", "pending_key", "metadata", "__i18n"}
	values := [][]interface{}{{
		task.ID, task.TargetType, task.TargetID, task.RequestType, task.Action, task.Status, task.RequestedBy,
		nullableText(task.SessionID), nullableText(task.BotID), nullableText(task.TeamID), task.CurrentStep,
		task.CurrentApprovers, flowValue(task.Flow), task.History, task.Payload, nullableText(task.FlowID),
		nullableText(task.FlowSlug), task.FlowVersion, task.Revision, nullableTime(task.ExpiresAt),
		nullableTime(task.DecidedAt), nullableText(task.DecidedBy), nullableTime(task.FinalizingAt),
		nullableText(task.PendingKey), task.Metadata, task.I18n,
	}}
	return s.model.Insert(columns, values)
}

func (s *requestModelStore) Get(ctx context.Context, id string) (*ApprovalRequest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.model == nil {
		return nil, fmt.Errorf("%w: approval_requests model is unavailable", ErrNotFound)
	}
	if strings.TrimSpace(id) == "" {
		return nil, ErrNotFound
	}
	row, err := s.model.Find(id, model.QueryParam{})
	if err != nil {
		return nil, ErrNotFound
	}
	task := requestFromRow(row)
	return &task, nil
}

func (s *requestModelStore) List(ctx context.Context, filter RequestFilter) ([]*ApprovalRequest, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if s == nil || s.model == nil {
		return nil, 0, fmt.Errorf("%w: approval_requests model is unavailable", ErrInvalid)
	}
	param := model.QueryParam{}
	if filter.Status != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "status", Value: filter.Status})
	}
	if filter.TargetType != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "target_type", Value: filter.TargetType})
	}
	if filter.TargetID != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "target_id", Value: filter.TargetID})
	}
	if filter.RequestType != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "request_type", Value: filter.RequestType})
	}
	if filter.Action != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "action", Value: filter.Action})
	}
	if filter.RequestedBy != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "requested_by", Value: filter.RequestedBy})
	}
	if filter.TeamID != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "team_id", Value: filter.TeamID})
	}
	param.Orders = []model.QueryOrder{{Column: "created_at", Option: "desc"}}
	rows, err := s.model.Get(param)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*ApprovalRequest, 0, len(rows))
	for _, row := range rows {
		task := requestFromRow(row)
		out = append(out, &task)
	}
	return out, len(out), nil
}

func (s *requestModelStore) ListDue(ctx context.Context, now time.Time, limit int) ([]*ApprovalRequest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.model == nil {
		return nil, fmt.Errorf("%w: approval_requests model is unavailable", ErrInvalid)
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.model.Get(model.QueryParam{
		Wheres: []model.QueryWhere{
			{Column: "status", Value: StatusPending},
			{Column: "finalizing_at", OP: "null"},
			{Column: "expires_at", Value: now, OP: "le"},
		},
		Orders: []model.QueryOrder{{Column: "expires_at", Option: "asc"}},
		Limit:  limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]*ApprovalRequest, 0, len(rows))
	for _, row := range rows {
		task := requestFromRow(row)
		out = append(out, &task)
	}
	return out, nil
}

func (s *requestModelStore) UpdateWhere(ctx context.Context, where RequestWhere, row maps.MapStrAny) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if s == nil || s.model == nil {
		return 0, fmt.Errorf("%w: approval_requests model is unavailable", ErrInvalid)
	}
	param := model.QueryParam{}
	if where.ID != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "id", Value: where.ID})
	}
	if where.Status != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "status", Value: where.Status})
	}
	if where.Revision != nil {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "revision", Value: *where.Revision})
	}
	if where.FinalizingAtIsNull {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "finalizing_at", OP: "null"})
	}
	if where.FinalizingAtNotNull {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "finalizing_at", OP: "notnull"})
	}
	if where.PendingKey != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "pending_key", Value: where.PendingKey})
	}
	if len(row) == 0 {
		return 0, nil
	}
	return s.model.UpdateWhere(param, row)
}

func (s *requestModelStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.model == nil {
		return fmt.Errorf("%w: approval_requests model is unavailable", ErrInvalid)
	}
	return s.model.Delete(id)
}

func requestFromRow(row map[string]interface{}) ApprovalRequest {
	task := ApprovalRequest{
		ID:               stringField(row, "id"),
		TargetType:       stringField(row, "target_type"),
		TargetID:         stringField(row, "target_id"),
		RequestType:      stringField(row, "request_type"),
		Action:           stringField(row, "action"),
		Status:           stringField(row, "status"),
		RequestedBy:      stringField(row, "requested_by"),
		SessionID:        stringField(row, "session_id"),
		BotID:            stringField(row, "bot_id"),
		TeamID:           stringField(row, "team_id"),
		CurrentStep:      intField(row, "current_step"),
		FlowID:           stringField(row, "flow_id"),
		FlowSlug:         stringField(row, "flow_slug"),
		FlowVersion:      intField(row, "flow_version"),
		Revision:         intField(row, "revision"),
		ExpiresAt:        timeField(row["expires_at"]),
		DecidedAt:        timeField(row["decided_at"]),
		DecidedBy:        stringField(row, "decided_by"),
		FinalizingAt:     timeField(row["finalizing_at"]),
		PendingKey:       stringField(row, "pending_key"),
		CreatedAt:        timeFieldDefault(row["created_at"]),
		UpdatedAt:        timeFieldDefault(row["updated_at"]),
		CurrentApprovers: stringSliceField(row["current_approvers"]),
		Payload:          mapField(row["payload"]),
		Metadata:         mapField(row["metadata"]),
		I18n:             mapField(row["__i18n"]),
	}
	_ = decodeJSON(row["flow"], &task.Flow)
	_ = decodeJSON(row["history"], &task.History)
	if task.CurrentApprovers == nil {
		task.CurrentApprovers = []string{}
	}
	if task.History == nil {
		task.History = []HistoryEntry{}
	}
	return task
}

func flowValue(flow *Flow) interface{} {
	if flow == nil {
		return nil
	}
	raw, _ := json.Marshal(flow)
	var out map[string]interface{}
	_ = json.Unmarshal(raw, &out)
	return out
}

func decodeJSON(value interface{}, target interface{}) error {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case string:
		if v == "" {
			return nil
		}
		return json.Unmarshal([]byte(v), target)
	case []byte:
		return json.Unmarshal(v, target)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, target)
	}
}

func stringField(row map[string]interface{}, key string) string {
	if row == nil || row[key] == nil {
		return ""
	}
	if v, ok := row[key].(string); ok {
		return v
	}
	return fmt.Sprint(row[key])
}

func intField(row map[string]interface{}, key string) int {
	if row == nil || row[key] == nil {
		return 0
	}
	switch v := row[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		var out int
		_, _ = fmt.Sscanf(v, "%d", &out)
		return out
	default:
		return 0
	}
}

func intPtrField(row map[string]interface{}, key string) *int {
	if row == nil || row[key] == nil {
		return nil
	}
	value := intField(row, key)
	return &value
}

func stringSliceField(value interface{}) []string {
	if value == nil {
		return []string{}
	}
	switch v := value.(type) {
	case []string:
		return append([]string{}, v...)
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if item != nil {
				out = append(out, fmt.Sprint(item))
			}
		}
		return out
	case string:
		var out []string
		if err := decodeJSON(v, &out); err == nil {
			return out
		}
	}
	return []string{}
}

func mapField(value interface{}) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	switch v := value.(type) {
	case map[string]any:
		return v
	case string:
		var out map[string]any
		if err := decodeJSON(v, &out); err == nil {
			return out
		}
	}
	return map[string]any{}
}

func timeField(value interface{}) *time.Time {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case time.Time:
		t := v
		return &t
	case string:
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05Z"} {
			if t, err := time.Parse(layout, v); err == nil {
				return &t
			}
		}
	}
	return nil
}

func timeFieldDefault(value interface{}) time.Time {
	if t := timeField(value); t != nil {
		return *t
	}
	return time.Time{}
}

func nullableTime(value *time.Time) interface{} {
	if value == nil {
		return nil
	}
	return *value
}

func nullableText(value string) interface{} {
	if value == "" {
		return nil
	}
	return value
}

func nullableInt(value *int) interface{} {
	if value == nil {
		return nil
	}
	return *value
}
