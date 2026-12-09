package grant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/kun/maps"
	commontypes "github.com/yaoapp/yao/modules/types"
)

// Service implements the generic grant capability.
type Service struct {
	store grantStore
	now   func() time.Time
}

// New creates a grant service backed by the loaded access_grants model.
func New() *Service {
	return &Service{store: grantStoreOrNil(), now: func() time.Time { return time.Now().UTC() }}
}

func newWithStore(store grantStore) *Service {
	return &Service{store: store, now: func() time.Time { return time.Now().UTC() }}
}

func (s *Service) storeOrErr() (grantStore, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("%w: access_grants model is not loaded", ErrInvalid)
	}
	return s.store, nil
}

func (s *Service) nowTime() time.Time {
	if s == nil || s.now == nil {
		return time.Now().UTC()
	}
	return s.now().UTC()
}

// Authorize checks whether the subject has all requested permissions.
func (s *Service) Authorize(ctx context.Context, req AccessRequest) (Decision, error) {
	decision := Decision{Permissions: []string{}, GrantIDs: []string{}, Sources: []string{}, Missing: []string{}}
	if err := validateAccessRequest(req); err != nil {
		return decision, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		return decision, err
	}
	rows, err := store.Get(model.QueryParam{Wheres: []model.QueryWhere{
		{Column: "resource_type", Value: req.Resource.Type},
		{Column: "resource_id", Value: req.Resource.ID},
		{Column: "status", Value: StatusActive},
	}})
	if err != nil {
		return decision, err
	}
	now := s.nowTime()
	grants := make([]Grant, 0, len(rows))
	for _, row := range rows {
		g := grantFromRow(row)
		if !grantMatches(g, req.Subject, now) {
			continue
		}
		grants = append(grants, g)
	}
	return applyGrants(decision, grants, req.Permissions), nil
}

// AuthorizeMany checks many resources for one subject.
func (s *Service) AuthorizeMany(ctx context.Context, subject Subject, resourceType string, resourceIDs []string, permissions ...string) (map[string]Decision, error) {
	out := map[string]Decision{}
	ids := uniqueNonEmpty(resourceIDs)
	if len(ids) == 0 {
		return out, nil
	}
	if !validResourceType(resourceType) {
		return out, fmt.Errorf("%w: invalid resource type", ErrInvalid)
	}
	for _, id := range ids {
		out[id] = Decision{Permissions: []string{}, GrantIDs: []string{}, Sources: []string{}, Missing: []string{}}
	}
	store, err := s.storeOrErr()
	if err != nil {
		return out, err
	}
	const chunkSize = 200
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		rows, err := store.Get(model.QueryParam{Wheres: []model.QueryWhere{
			{Column: "resource_type", Value: resourceType},
			{Column: "resource_id", Value: chunk, OP: "in"},
			{Column: "status", Value: StatusActive},
		}})
		if err != nil {
			return nil, err
		}
		now := s.nowTime()
		byResource := map[string][]Grant{}
		for _, row := range rows {
			g := grantFromRow(row)
			if !grantMatches(g, subject, now) {
				continue
			}
			byResource[g.ResourceID] = append(byResource[g.ResourceID], g)
		}
		for _, id := range chunk {
			out[id] = applyGrants(out[id], byResource[id], permissions)
		}
	}
	return out, nil
}

// ListAccessibleIDs returns IDs accessible to one subject.
func (s *Service) ListAccessibleIDs(ctx context.Context, subject Subject, resourceType string, permission string, limit int) ([]string, error) {
	if !validResourceType(resourceType) {
		return nil, fmt.Errorf("%w: invalid resource type", ErrInvalid)
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	store, err := s.storeOrErr()
	if err != nil {
		return nil, err
	}
	rows, err := store.Get(model.QueryParam{Wheres: []model.QueryWhere{
		{Column: "resource_type", Value: resourceType},
		{Column: "status", Value: StatusActive},
	}})
	if err != nil {
		return nil, err
	}
	now := s.nowTime()
	seen := map[string]bool{}
	out := []string{}
	for _, row := range rows {
		g := grantFromRow(row)
		if !grantMatches(g, subject, now) {
			continue
		}
		if permission != "" && !contains(g.Permissions, permission) {
			continue
		}
		if g.ResourceID == "" || seen[g.ResourceID] {
			continue
		}
		seen[g.ResourceID] = true
		out = append(out, g.ResourceID)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// List returns the management/audit list.
func (s *Service) List(ctx context.Context, filter Filter) (commontypes.Page[Grant], error) {
	page := filter.Pagination.Normalize()
	store, err := s.storeOrErr()
	if err != nil {
		return commontypes.EmptyPage[Grant](page.Page, page.PageSize), err
	}
	param := model.QueryParam{}
	if filter.ResourceType != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "resource_type", Value: filter.ResourceType})
	}
	if filter.ResourceID != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "resource_id", Value: filter.ResourceID})
	}
	if filter.SubjectType != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "subject_type", Value: filter.SubjectType})
	}
	if filter.SubjectID != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "subject_id", Value: filter.SubjectID})
	}
	if filter.Status != "" {
		param.Wheres = append(param.Wheres, model.QueryWhere{Column: "status", Value: filter.Status})
	}
	param.Orders = []model.QueryOrder{{Column: "created_at", Option: "desc"}}
	rows, err := store.Get(param)
	if err != nil {
		return commontypes.EmptyPage[Grant](page.Page, page.PageSize), err
	}
	items := make([]Grant, 0, len(rows))
	for _, row := range rows {
		g := grantFromRow(row)
		if filter.Permission != "" && !contains(g.Permissions, filter.Permission) {
			continue
		}
		items = append(items, g)
	}
	total := len(items)
	start := page.Offset()
	if start > total {
		start = total
	}
	end := start + page.PageSize
	if end > total {
		end = total
	}
	return commontypes.NewPage(items[start:end], total, page.Page, page.PageSize), nil
}

// EnsureActive idempotently creates or merges one active grant.
func (s *Service) EnsureActive(ctx context.Context, input GrantInput) (Change, error) {
	normalized, err := normalizeGrantInput(input)
	if err != nil {
		return Change{}, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		return Change{}, err
	}
	now := s.nowTime()
	rows, err := store.Get(model.QueryParam{Wheres: []model.QueryWhere{
		{Column: "resource_type", Value: normalized.ResourceType},
		{Column: "resource_id", Value: normalized.ResourceID},
		{Column: "subject_type", Value: normalized.SubjectType},
		{Column: "subject_id", Value: normalized.SubjectID},
		{Column: "status", Value: StatusActive},
	}})
	if err != nil {
		return Change{}, err
	}
	// Expire rows whose expiry passed before deciding the active row.
	for _, row := range rows {
		g := grantFromRow(row)
		if g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
			_, err := store.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{
				{Column: "id", Value: g.ID},
				{Column: "status", Value: StatusActive},
			}}, maps.MapStrAny{"status": StatusExpired, "active_key": nil})
			if err != nil {
				return Change{}, err
			}
		}
	}
	rows, err = store.Get(model.QueryParam{Wheres: []model.QueryWhere{
		{Column: "resource_type", Value: normalized.ResourceType},
		{Column: "resource_id", Value: normalized.ResourceID},
		{Column: "subject_type", Value: normalized.SubjectType},
		{Column: "subject_id", Value: normalized.SubjectID},
		{Column: "status", Value: StatusActive},
	}})
	if err != nil {
		return Change{}, err
	}
	if len(rows) > 0 {
		current := grantFromRow(rows[0])
		previous := cloneGrant(current)
		permissions := union(current.Permissions, normalized.Permissions)
		metadata := mergeMetadata(current.Metadata, normalized.Metadata)
		approvalIDs := stringSliceFromAny(current.Metadata["approvals"])
		approvalIDs = append(approvalIDs, current.ApprovalRequestID, normalized.ApprovalRequestID)
		metadata["approvals"] = uniqueNonEmpty(approvalIDs)
		key := activeKey(normalized.ResourceType, normalized.ResourceID, normalized.SubjectType, normalized.SubjectID)
		row := maps.MapStrAny{
			"permissions":         permissions,
			"approval_request_id": nullableString(normalized.ApprovalRequestID),
			"granted_by":          nullableString(normalized.GrantedBy),
			"expires_at":          nullableTime(normalized.ExpiresAt),
			"active_key":          key,
			"metadata":            metadata,
		}
		affected, err := store.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{
			{Column: "id", Value: current.ID},
			{Column: "status", Value: StatusActive},
		}}, row)
		if err != nil {
			if isUniqueError(err) {
				return Change{}, ErrConflict
			}
			return Change{}, err
		}
		if affected == 0 {
			return Change{}, ErrConflict
		}
		updated, err := store.Find(current.ID, model.QueryParam{})
		if err != nil {
			return Change{}, err
		}
		g := grantFromRow(updated)
		return Change{Grant: &g, Previous: &previous, Created: false}, nil
	}

	newMetadata := cloneMetadata(normalized.Metadata)
	if normalized.ApprovalRequestID != "" {
		newMetadata["approvals"] = []string{normalized.ApprovalRequestID}
	}
	grant := Grant{
		ID:                NewGrantID(),
		ResourceType:      normalized.ResourceType,
		ResourceID:        normalized.ResourceID,
		SubjectType:       normalized.SubjectType,
		SubjectID:         normalized.SubjectID,
		Permissions:       normalized.Permissions,
		Status:            StatusActive,
		ApprovalRequestID: normalized.ApprovalRequestID,
		GrantedBy:         normalized.GrantedBy,
		ExpiresAt:         normalized.ExpiresAt,
		Metadata:          newMetadata,
	}
	columns := []string{"id", "resource_type", "resource_id", "subject_type", "subject_id", "permissions", "status", "approval_request_id", "granted_by", "expires_at", "active_key", "metadata"}
	values := [][]interface{}{{
		grant.ID, grant.ResourceType, grant.ResourceID, grant.SubjectType, grant.SubjectID,
		grant.Permissions, grant.Status, nullableString(grant.ApprovalRequestID),
		nullableString(grant.GrantedBy), nullableTime(grant.ExpiresAt),
		activeKey(grant.ResourceType, grant.ResourceID, grant.SubjectType, grant.SubjectID), grant.Metadata,
	}}
	if err := store.Insert(columns, values); err != nil {
		if isUniqueError(err) {
			// Another writer won the active_key race. Retry as a merge.
			return s.EnsureActive(ctx, input)
		}
		return Change{}, err
	}
	row, err := store.Find(grant.ID, model.QueryParam{})
	if err != nil {
		return Change{}, err
	}
	g := grantFromRow(row)
	return Change{Grant: &g, Previous: nil, Created: true}, nil
}

// Rollback reverses one EnsureActive change.
func (s *Service) Rollback(ctx context.Context, change Change) error {
	store, err := s.storeOrErr()
	if err != nil {
		return err
	}
	if change.Grant == nil || change.Grant.ID == "" {
		return fmt.Errorf("%w: empty change", ErrRollback)
	}
	if change.Created || change.Previous == nil {
		affected, err := store.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{
			{Column: "id", Value: change.Grant.ID},
			{Column: "approval_request_id", Value: nullableString(change.Grant.ApprovalRequestID)},
			{Column: "status", Value: StatusActive},
		}}, maps.MapStrAny{"status": StatusRevoked, "active_key": nil, "metadata": mergeMetadata(change.Grant.Metadata, map[string]any{"rollback": "created"})})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrRollback, err)
		}
		if affected == 0 {
			return fmt.Errorf("%w: created grant was modified by another write", ErrRollback)
		}
		if err := store.Delete(change.Grant.ID); err != nil {
			return fmt.Errorf("%w: %v", ErrRollback, err)
		}
		return nil
	}
	previous := change.Previous
	key := ""
	if previous.Status == StatusActive {
		key = activeKey(previous.ResourceType, previous.ResourceID, previous.SubjectType, previous.SubjectID)
	}
	affected, err := store.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{
		{Column: "id", Value: previous.ID},
		{Column: "approval_request_id", Value: nullableString(change.Grant.ApprovalRequestID)},
	}}, maps.MapStrAny{
		"permissions":         previous.Permissions,
		"status":              previous.Status,
		"approval_request_id": nullableString(previous.ApprovalRequestID),
		"granted_by":          nullableString(previous.GrantedBy),
		"expires_at":          nullableTime(previous.ExpiresAt),
		"metadata":            previous.Metadata,
		"active_key":          nullableString(key),
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRollback, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: grant was modified by another write", ErrRollback)
	}
	return nil
}

// Revoke marks a grant revoked.
func (s *Service) Revoke(ctx context.Context, id string, actorID string, reason string) (*Grant, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("%w: grant id is required", ErrInvalid)
	}
	store, err := s.storeOrErr()
	if err != nil {
		return nil, err
	}
	current, err := store.Find(id, model.QueryParam{})
	if err != nil {
		return nil, ErrNotFound
	}
	g := grantFromRow(current)
	metadata := mergeMetadata(g.Metadata, map[string]any{"revoked_by": actorID, "revoke_reason": reason, "revoked_at": s.nowTime().Format(time.RFC3339)})
	affected, err := store.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{{Column: "id", Value: id}}}, maps.MapStrAny{
		"status":     StatusRevoked,
		"active_key": nil,
		"metadata":   metadata,
	})
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, ErrNotFound
	}
	row, err := store.Find(id, model.QueryParam{})
	if err != nil {
		return nil, err
	}
	out := grantFromRow(row)
	return &out, nil
}

// RevokeResource revokes every active grant for one resource. It is used by
// resource deletion so a removed resource cannot leave usable grants behind.
func (s *Service) RevokeResource(ctx context.Context, resourceType, resourceID, actorID, reason string) (int, error) {
	if !validResourceType(resourceType) {
		return 0, fmt.Errorf("%w: invalid resource type", ErrInvalid)
	}
	if strings.TrimSpace(resourceID) == "" {
		return 0, fmt.Errorf("%w: resource_id is required", ErrInvalid)
	}
	const pageSize = 1000
	revoked := 0
	for {
		// Always request the first page: revoked rows no longer match the
		// active filter, so a higher offset would skip remaining grants.
		page, err := s.List(ctx, Filter{
			ResourceType: resourceType,
			ResourceID:   resourceID,
			Status:       StatusActive,
			Pagination:   commontypes.Pagination{Page: 1, PageSize: pageSize},
		})
		if err != nil {
			return revoked, err
		}
		if len(page.Data) == 0 {
			break
		}
		for _, item := range page.Data {
			if _, err := s.Revoke(ctx, item.ID, actorID, reason); err != nil {
				return revoked, err
			}
			revoked++
		}
		if len(page.Data) < pageSize {
			break
		}
	}
	return revoked, nil
}

// ExpireDue marks active grants whose expiry has passed.
func (s *Service) ExpireDue(ctx context.Context, now time.Time, limit int) (int, error) {
	store, err := s.storeOrErr()
	if err != nil {
		return 0, err
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := store.Get(model.QueryParam{
		Wheres: []model.QueryWhere{
			{Column: "status", Value: StatusActive},
			{Column: "expires_at", Value: now, OP: "le"},
		},
		Limit: limit,
	})
	if err != nil {
		return 0, err
	}
	count := 0
	for _, row := range rows {
		g := grantFromRow(row)
		affected, err := store.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{
			{Column: "id", Value: g.ID},
			{Column: "status", Value: StatusActive},
		}}, maps.MapStrAny{"status": StatusExpired, "active_key": nil})
		if err != nil {
			return count, err
		}
		if affected > 0 {
			count++
		}
	}
	return count, nil
}

func validateAccessRequest(req AccessRequest) error {
	if req.Subject.UserID == "" && req.Subject.TeamID == "" {
		return fmt.Errorf("%w: subject is required", ErrInvalid)
	}
	if !validResourceType(req.Resource.Type) || req.Resource.ID == "" {
		return fmt.Errorf("%w: invalid resource", ErrInvalid)
	}
	return nil
}

func normalizeGrantInput(input GrantInput) (GrantInput, error) {
	input.ResourceType = strings.TrimSpace(input.ResourceType)
	input.ResourceID = strings.TrimSpace(input.ResourceID)
	input.SubjectType = strings.TrimSpace(input.SubjectType)
	input.SubjectID = strings.TrimSpace(input.SubjectID)
	input.ApprovalRequestID = strings.TrimSpace(input.ApprovalRequestID)
	input.GrantedBy = strings.TrimSpace(input.GrantedBy)
	if !validResourceType(input.ResourceType) || input.ResourceID == "" {
		return input, fmt.Errorf("%w: invalid resource", ErrInvalid)
	}
	if input.SubjectType != SubjectUser && input.SubjectType != SubjectTeam {
		return input, fmt.Errorf("%w: only user/team subjects are supported", ErrUnsupported)
	}
	if input.SubjectID == "" {
		return input, fmt.Errorf("%w: subject id is required", ErrInvalid)
	}
	input.Permissions = uniqueNonEmpty(input.Permissions)
	if len(input.Permissions) == 0 {
		return input, fmt.Errorf("%w: permissions are required", ErrInvalid)
	}
	if input.Metadata == nil {
		input.Metadata = map[string]any{}
	}
	return input, nil
}

func stringSliceFromAny(value interface{}) []string {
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
	default:
		return []string{}
	}
}

func validResourceType(value string) bool {
	switch value {
	case ResourceApp, ResourceBot, ResourceSession, ResourceBoard, ResourceComputer, ResourceWorkspace, ResourceResource, ResourceVault, ResourceVaultGroup, ResourceVaultItem:
		return true
	default:
		return false
	}
}

func grantMatches(g Grant, subject Subject, now time.Time) bool {
	if g.Status != StatusActive {
		return false
	}
	if g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
		return false
	}
	switch g.SubjectType {
	case SubjectUser:
		return subject.UserID != "" && g.SubjectID == subject.UserID
	case SubjectTeam:
		return subject.TeamID != "" && g.SubjectID == subject.TeamID
	default:
		return false
	}
}

func applyGrants(decision Decision, grants []Grant, required []string) Decision {
	required = uniqueNonEmpty(required)
	permissions := []string{}
	grantIDs := []string{}
	sources := []string{}
	var expiresAt *time.Time
	for _, g := range grants {
		permissions = union(permissions, g.Permissions)
		grantIDs = append(grantIDs, g.ID)
		sources = append(sources, g.SubjectType)
		if g.ExpiresAt != nil && (expiresAt == nil || g.ExpiresAt.Before(*expiresAt)) {
			t := *g.ExpiresAt
			expiresAt = &t
		}
	}
	missing := []string{}
	for _, permission := range required {
		if !contains(permissions, permission) {
			missing = append(missing, permission)
		}
	}
	decision.Permissions = union(decision.Permissions, permissions)
	decision.GrantIDs = uniqueNonEmpty(append(decision.GrantIDs, grantIDs...))
	decision.Sources = uniqueNonEmpty(append(decision.Sources, sources...))
	if expiresAt != nil && (decision.ExpiresAt == nil || expiresAt.Before(*decision.ExpiresAt)) {
		decision.ExpiresAt = expiresAt
	}
	decision.Missing = uniqueNonEmpty(append(decision.Missing, missing...))
	decision.Allowed = len(grants) > 0 && len(decision.Missing) == 0
	return decision
}

func activeKey(resourceType, resourceID, subjectType, subjectID string) string {
	raw, _ := json.Marshal([]string{resourceType, resourceID, subjectType, subjectID})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func cloneGrant(g Grant) Grant {
	out := g
	out.Permissions = append([]string{}, g.Permissions...)
	out.Metadata = cloneMetadata(g.Metadata)
	if g.ExpiresAt != nil {
		t := *g.ExpiresAt
		out.ExpiresAt = &t
	}
	return out
}

func mergeMetadata(current, next map[string]any) map[string]any {
	out := cloneMetadata(current)
	for key, value := range next {
		out[key] = value
	}
	return out
}

func cloneMetadata(value map[string]any) map[string]any {
	out := map[string]any{}
	for key, item := range value {
		out[key] = item
	}
	return out
}

func uniqueNonEmpty(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func union(left, right []string) []string {
	return uniqueNonEmpty(append(append([]string{}, left...), right...))
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func nullableString(value string) interface{} {
	if value == "" {
		return nil
	}
	return value
}

func nullableTime(value *time.Time) interface{} {
	if value == nil {
		return nil
	}
	return *value
}

func isUniqueError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique") || strings.Contains(message, "duplicate key") || strings.Contains(message, "constraint")
}

// NormalizeActiveKeys backfills active_key for legacy active rows and revokes
// duplicate active rows for the same resource+subject. It is the one-time
// migration/preflight helper referenced by R-25 §13.1.
func (s *Service) NormalizeActiveKeys(ctx context.Context, limit int) (int, error) {
	store, err := s.storeOrErr()
	if err != nil {
		return 0, err
	}
	if limit <= 0 {
		limit = 1000
	}
	rows, err := store.Get(model.QueryParam{
		Wheres: []model.QueryWhere{{Column: "status", Value: StatusActive}},
		Orders: []model.QueryOrder{{Column: "created_at", Option: "desc"}},
		Limit:  limit,
	})
	if err != nil {
		return 0, err
	}
	groups := map[string][]Grant{}
	for _, row := range rows {
		g := grantFromRow(row)
		key := activeKey(g.ResourceType, g.ResourceID, g.SubjectType, g.SubjectID)
		groups[key] = append(groups[key], g)
	}
	changed := 0
	for key, group := range groups {
		if len(group) == 0 {
			continue
		}
		keep := 0
		for i, item := range group {
			if item.ActiveKey == key {
				keep = i
				break
			}
		}
		for i, item := range group {
			if i == keep {
				if item.ActiveKey != key {
					affected, err := store.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{{Column: "id", Value: item.ID}, {Column: "status", Value: StatusActive}}}, maps.MapStrAny{"active_key": key})
					if err != nil {
						return changed, err
					}
					changed += affected
				}
				continue
			}
			affected, err := store.UpdateWhere(model.QueryParam{Wheres: []model.QueryWhere{{Column: "id", Value: item.ID}, {Column: "status", Value: StatusActive}}}, maps.MapStrAny{"status": StatusRevoked, "active_key": nil, "metadata": mergeMetadata(item.Metadata, map[string]any{"normalized_duplicate": true})})
			if err != nil {
				return changed, err
			}
			changed += affected
		}
	}
	return changed, nil
}
