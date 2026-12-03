package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
	"github.com/yaoapp/yao/modules/workspace/types"
)

const modelName = "__yao.workspaces"

// Store is the persistence subset used by the Workspace service.
type Store interface {
	List(ctx context.Context, filter types.Filter) ([]types.Workspace, error)
	Get(ctx context.Context, id string) (*types.Workspace, error)
	GetByIdempotency(ctx context.Context, key string) (*types.Workspace, error)
	Create(ctx context.Context, item *types.Workspace, idempotencyKey, requestHash string) error
	Update(ctx context.Context, id string, fields map[string]interface{}) error
	Delete(ctx context.Context, id string) error
}

type modelAPI interface {
	Find(id interface{}, param model.QueryParam) (maps.MapStr, error)
	Get(param model.QueryParam) ([]maps.MapStr, error)
	Insert(columns []string, rows [][]interface{}) error
	Update(id interface{}, row maps.MapStrAny) error
	Delete(id interface{}) error
}

type modelStore struct {
	model modelAPI
}

func (s *modelStore) List(ctx context.Context, filter types.Filter) ([]types.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	param := model.QueryParam{}
	add := func(column string, value interface{}) {
		if value != nil && fmt.Sprint(value) != "" {
			param.Wheres = append(param.Wheres, model.QueryWhere{Column: column, Value: value})
		}
	}
	add("computer_id", filter.ComputerID)
	add("scope", filter.Scope)
	add("status", filter.Status)
	if filter.Listed != nil {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "listed", Value: *filter.Listed})
	}
	add("__yao_created_by", filter.UserID)
	add("__yao_team_id", filter.TeamID)
	if len(filter.IDs) > 0 {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "id", Value: filter.IDs, OP: "in"})
	}
	param.Orders = []model.QueryOrder{
		{Column: "pinned", Option: "desc"},
		{Column: "position", Option: "asc"},
		{Column: "updated_at", Option: "desc"},
	}
	rows, err := s.model.Get(param)
	if err != nil {
		return nil, err
	}
	out := make([]types.Workspace, 0, len(rows))
	for _, row := range rows {
		out = append(out, workspaceFromRow(row))
	}
	return out, nil
}

func (s *modelStore) Get(ctx context.Context, id string) (*types.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	row, err := s.model.Find(id, model.QueryParam{})
	if err != nil {
		return nil, ErrNotFound
	}
	item := workspaceFromRow(row)
	return &item, nil
}

func (s *modelStore) GetByIdempotency(ctx context.Context, key string) (*types.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := s.model.Get(model.QueryParam{Wheres: []model.QueryWhere{{Column: "idempotency_key", Value: key}}})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	item := workspaceFromRow(rows[0])
	return &item, nil
}

func (s *modelStore) Create(ctx context.Context, item *types.Workspace, idempotencyKey, requestHash string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	metadata := item.Metadata
	if metadata == nil {
		metadata = map[string]interface{}{}
	}
	columns := []string{
		"id", "name", "description", "scope", "visibility", "computer_id", "remote_id",
		"status", "position", "pinned", "listed", "metadata", "__yao_created_by", "__yao_team_id",
	}
	values := []interface{}{
		item.ID, item.Name, item.Description, item.Scope, item.Visibility, item.ComputerID, item.RemoteID,
		item.Status, item.Position, item.Pinned, item.Listed, metadata, item.UserID, item.TeamID,
	}
	if idempotencyKey != "" {
		columns = append(columns, "idempotency_key", "request_hash")
		values = append(values, idempotencyKey, requestHash)
	}
	return s.model.Insert(columns, [][]interface{}{values})
}

func (s *modelStore) Update(ctx context.Context, id string, fields map[string]interface{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(fields) == 0 {
		return nil
	}
	return s.model.Update(id, fields)
}

func (s *modelStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.model.Delete(id)
}

func workspaceFromRow(row map[string]interface{}) types.Workspace {
	item := types.Workspace{
		ID:          stringValue(row, "id"),
		Name:        stringValue(row, "name"),
		Description: stringValue(row, "description"),
		Scope:       stringValue(row, "scope"),
		Visibility:  stringValue(row, "visibility"),
		ComputerID:  stringValue(row, "computer_id"),
		RemoteID:    stringValue(row, "remote_id"),
		Status:      stringValue(row, "status"),
		Position:    intValue(row, "position"),
		Pinned:      boolValue(row, "pinned"),
		Listed:      boolValue(row, "listed"),
		UserID:      stringValue(row, "__yao_created_by"),
		TeamID:      stringValue(row, "__yao_team_id"),
	}
	switch value := row["metadata"].(type) {
	case map[string]interface{}:
		item.Metadata = value
	case string:
		if value != "" {
			var decoded map[string]interface{}
			if err := json.Unmarshal([]byte(value), &decoded); err == nil {
				item.Metadata = decoded
			}
		}
	}
	switch value := row["__i18n"].(type) {
	case map[string]interface{}:
		item.I18n = decodeI18n(value)
	case string:
		if value != "" {
			var decoded map[string]interface{}
			if err := json.Unmarshal([]byte(value), &decoded); err == nil {
				item.I18n = decodeI18n(decoded)
			}
		}
	}
	item.CreatedAt = timeValue(row["created_at"])
	item.UpdatedAt = timeValue(row["updated_at"])
	return item
}

func decodeI18n(raw map[string]interface{}) map[string]types.LocalizedWorkspace {
	out := map[string]types.LocalizedWorkspace{}
	for locale, value := range raw {
		entry, ok := value.(map[string]interface{})
		if !ok {
			continue
		}
		item := types.LocalizedWorkspace{}
		if name, ok := entry["name"].(string); ok {
			item.Name = name
		}
		if description, ok := entry["description"].(string); ok {
			item.Description = description
		}
		if item.Name != "" || item.Description != "" {
			out[locale] = item
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func stringValue(row map[string]interface{}, key string) string {
	if row[key] == nil {
		return ""
	}
	if value, ok := row[key].(string); ok {
		return value
	}
	return fmt.Sprint(row[key])
}

func intValue(row map[string]interface{}, key string) int {
	switch value := row[key].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	case string:
		var out int
		if _, err := fmt.Sscan(value, &out); err == nil {
			return out
		}
	}
	return 0
}

func boolValue(row map[string]interface{}, key string) bool {
	switch value := row[key].(type) {
	case bool:
		return value
	case int:
		return value != 0
	case int64:
		return value != 0
	case string:
		return value == "1" || value == "true"
	}
	return false
}

func timeValue(value interface{}) time.Time {
	switch item := value.(type) {
	case time.Time:
		return item
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
			if parsed, err := time.Parse(layout, item); err == nil {
				return parsed
			}
		}
	}
	return time.Time{}
}

func newModelStore() Store {
	if !model.Exists(modelName) {
		return nil
	}
	return &modelStore{model: model.Select(modelName)}
}
