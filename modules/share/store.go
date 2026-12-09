package share

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
)

const modelName = "__yao.shares"

type modelAPI interface {
	Find(id interface{}, param model.QueryParam) (maps.MapStr, error)
	Get(param model.QueryParam) ([]maps.MapStr, error)
	Insert(columns []string, rows [][]interface{}) error
	Update(id interface{}, row maps.MapStrAny) error
}

type modelStore struct {
	model modelAPI
}

// NewService creates a service backed by the loaded shares model.
func NewService() *Service {
	return New(newModelStore(), nil)
}

func newModelStore() Store {
	if !model.Exists(modelName) {
		return nil
	}
	return &modelStore{model: model.Select(modelName)}
}

func (s *modelStore) Create(ctx context.Context, item *Share) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	metadata := item.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	columns := []string{
		"id", "resource_type", "resource_id", "resource_ref", "provider_type", "provider_ref",
		"otp_code", "created_by", "idempotency_key", "request_hash", "expires_at", "status", "metadata",
	}
	values := []interface{}{
		item.ID, item.ResourceType, item.ResourceID, item.ResourceRef, item.ProviderType, item.ProviderRef,
		item.OTPCode, item.CreatedBy, nullableString(item.IdempotencyKey), item.RequestHash,
		item.ExpiresAt, item.Status, metadata,
	}
	return s.model.Insert(columns, [][]interface{}{values})
}

func (s *modelStore) Get(ctx context.Context, id string) (*Share, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	row, err := s.model.Find(id, model.QueryParam{})
	if err != nil {
		return nil, ErrNotFound
	}
	item := shareFromRow(row)
	return &item, nil
}

func (s *modelStore) GetByIdempotency(ctx context.Context, key string) (*Share, error) {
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
	item := shareFromRow(rows[0])
	return &item, nil
}

func (s *modelStore) Update(ctx context.Context, id string, fields map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(fields) == 0 {
		return nil
	}
	return s.model.Update(id, maps.MapStrAny(fields))
}

func (s *modelStore) ListInactiveBefore(ctx context.Context, now time.Time, limit int) ([]Share, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.model.Get(model.QueryParam{
		Wheres: []model.QueryWhere{{Column: "status", Value: []string{StatusCreating, StatusActive, StatusRevoked}, OP: "in"}},
		Limit:  limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]Share, 0, len(rows))
	for _, row := range rows {
		item := shareFromRow(row)
		if item.Status == StatusRevoked {
			if item.ProviderRef != "" {
				out = append(out, item)
			}
			continue
		}
		if !item.ExpiresAt.After(now) {
			out = append(out, item)
		}
	}
	return out, nil
}

func shareFromRow(row map[string]interface{}) Share {
	item := Share{
		ID:             stringValue(row, "id"),
		ResourceType:   stringValue(row, "resource_type"),
		ResourceID:     stringValue(row, "resource_id"),
		ResourceRef:    stringValue(row, "resource_ref"),
		ProviderType:   stringValue(row, "provider_type"),
		ProviderRef:    stringValue(row, "provider_ref"),
		OTPCode:        stringValue(row, "otp_code"),
		CreatedBy:      stringValue(row, "created_by"),
		IdempotencyKey: stringValue(row, "idempotency_key"),
		RequestHash:    stringValue(row, "request_hash"),
		ExpiresAt:      timeValue(row["expires_at"]),
		Status:         stringValue(row, "status"),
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
	item.CreatedAt = timeValue(row["created_at"])
	item.UpdatedAt = timeValue(row["updated_at"])
	return item
}

func nullableString(value string) interface{} {
	if value == "" {
		return nil
	}
	return value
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
