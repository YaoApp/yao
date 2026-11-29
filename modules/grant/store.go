package grant

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
)

const modelName = "__yao.access_grants"

type grantStore interface {
	Find(id interface{}, param model.QueryParam) (maps.MapStr, error)
	Get(param model.QueryParam) ([]maps.MapStr, error)
	Insert(columns []string, rows [][]interface{}) error
	UpdateWhere(param model.QueryParam, row maps.MapStrAny) (int, error)
	Delete(id interface{}) error
}

type modelGrantStore struct {
	model *model.Model
}

func (s *modelGrantStore) Find(id interface{}, param model.QueryParam) (maps.MapStr, error) {
	return s.model.Find(id, param)
}
func (s *modelGrantStore) Get(param model.QueryParam) ([]maps.MapStr, error) {
	return s.model.Get(param)
}
func (s *modelGrantStore) Insert(columns []string, rows [][]interface{}) error {
	return s.model.Insert(columns, rows)
}
func (s *modelGrantStore) UpdateWhere(param model.QueryParam, row maps.MapStrAny) (int, error) {
	return s.model.UpdateWhere(param, row)
}
func (s *modelGrantStore) Delete(id interface{}) error {
	return s.model.Delete(id)
}

func grantStoreOrNil() grantStore {
	if !model.Exists(modelName) {
		return nil
	}
	return &modelGrantStore{model: model.Select(modelName)}
}

func grantFromRow(row map[string]interface{}) Grant {
	g := Grant{
		ID:                stringValue(row, "id"),
		ResourceType:      stringValue(row, "resource_type"),
		ResourceID:        stringValue(row, "resource_id"),
		SubjectType:       stringValue(row, "subject_type"),
		SubjectID:         stringValue(row, "subject_id"),
		Status:            stringValue(row, "status"),
		ActiveKey:         stringValue(row, "active_key"),
		ApprovalRequestID: stringValue(row, "approval_request_id"),
		GrantedBy:         stringValue(row, "granted_by"),
		ExpiresAt:         timeValue(row["expires_at"]),
		CreatedAt:         timeValueDefault(row["created_at"]),
		UpdatedAt:         timeValueDefault(row["updated_at"]),
	}
	g.Permissions = stringSliceValue(row["permissions"])
	g.Metadata = mapValue(row["metadata"])
	return g
}

func stringValue(row map[string]interface{}, key string) string {
	if row == nil || row[key] == nil {
		return ""
	}
	if v, ok := row[key].(string); ok {
		return v
	}
	return fmt.Sprint(row[key])
}

func stringSliceValue(value interface{}) []string {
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
		decoder := json.NewDecoder(strings.NewReader(v))
		if err := decoder.Decode(&out); err == nil {
			return out
		}
	}
	return []string{}
}

func mapValue(value interface{}) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	switch v := value.(type) {
	case map[string]interface{}:
		return v
	case string:
		var out map[string]any
		if err := json.Unmarshal([]byte(v), &out); err == nil {
			return out
		}
	}
	return map[string]any{}
}

func timeValue(value interface{}) *time.Time {
	if value == nil {
		return nil
	}
	switch v := value.(type) {
	case time.Time:
		t := v
		return &t
	case string:
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return &t
		}
		for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05Z"} {
			if t, err := time.Parse(layout, v); err == nil {
				return &t
			}
		}
	}
	return nil
}

func timeValueDefault(value interface{}) time.Time {
	if t := timeValue(value); t != nil {
		return *t
	}
	return time.Time{}
}
