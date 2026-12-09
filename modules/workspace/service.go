package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	taiws "github.com/yaoapp/tai-golang/types"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/workspace/types"
)

// Access is the workspace/computer authorization capability supplied by the
// composition layer. The domain module does not depend on grant or HTTP.
type Access interface {
	IsAdmin(ctx context.Context, p Principal) bool
	AuthorizeWorkspace(ctx context.Context, p Principal, item *types.Workspace, permissions ...string) error
	AuthorizeComputer(ctx context.Context, p Principal, computerID string, permissions ...string) error
	ListAccessibleWorkspaceIDs(ctx context.Context, p Principal, permission string, limit int) ([]string, error)
	RevokeWorkspaceGrants(ctx context.Context, p Principal, workspaceID string) error
}

// Principal identifies the caller.
type Principal struct {
	UserID string
	TeamID string
	System bool
}

// ComputerReader reads the Computer bound to a Workspace.
type ComputerReader interface {
	Get(ctx context.Context, computerID string) (*computertypes.Computer, error)
}

// CreateOptions carries idempotency metadata from the HTTP layer.
type CreateOptions struct {
	IdempotencyKey string
	RequestHash    string
}

// CreateResult distinguishes a new Workspace from an idempotent replay.
type CreateResult struct {
	Workspace *types.Workspace
	Created   bool
}

// Service owns Workspace metadata, authorization, and runtime handles.
type Service struct {
	store     Store
	access    Access
	computers ComputerReader
	runtime   Runtime
}

// New creates a Workspace service backed by the loaded model.
func New() *Service {
	return &Service{store: newModelStore()}
}

// WithStore injects a persistence implementation (tests/composition).
func (s *Service) WithStore(store Store) *Service { s.store = store; return s }

// WithAccess attaches the authorization adapter.
func (s *Service) WithAccess(access Access) *Service { s.access = access; return s }

// WithComputers attaches the Computer reader.
func (s *Service) WithComputers(computers ComputerReader) *Service {
	s.computers = computers
	return s
}

// WithRuntime attaches the Tai runtime adapter.
func (s *Service) WithRuntime(runtime Runtime) *Service { s.runtime = runtime; return s }

func (s *Service) storeOrErr() (Store, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("%w: workspaces model is not loaded", ErrInvalid)
	}
	return s.store, nil
}

// List returns visible Workspace metadata.
func (s *Service) List(ctx context.Context, p Principal, filter types.Filter) (types.Page, error) {
	if err := ctx.Err(); err != nil {
		return types.Page{}, err
	}
	if p.UserID == "" {
		return types.Page{}, ErrForbidden
	}
	store, err := s.storeOrErr()
	if err != nil {
		return types.Page{}, err
	}
	page := filter.Page
	if page <= 0 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}
	admin := s.access != nil && s.access.IsAdmin(ctx, p)
	if admin {
		items, err := store.List(ctx, types.Filter{
			ComputerID: filter.ComputerID, Scope: filter.Scope, Status: filter.Status, Listed: filter.Listed,
		})
		if err != nil {
			return types.Page{}, err
		}
		return paginateWorkspaces(items, filter, page, pageSize), nil
	}
	items, err := store.List(ctx, types.Filter{
		ComputerID: filter.ComputerID, Scope: filter.Scope, Status: filter.Status, Listed: filter.Listed,
		UserID: p.UserID,
	})
	if err != nil {
		return types.Page{}, err
	}
	byID := map[string]types.Workspace{}
	for _, item := range items {
		byID[item.ID] = item
	}
	if s.access != nil {
		ids, err := s.access.ListAccessibleWorkspaceIDs(ctx, p, "read", 1000)
		if err != nil {
			return types.Page{}, err
		}
		useIDs, err := s.access.ListAccessibleWorkspaceIDs(ctx, p, "use", 1000)
		if err != nil {
			return types.Page{}, err
		}
		ids = append(ids, useIDs...)
		ids = uniqueIDs(ids)
		if len(ids) > 0 {
			shared, err := store.List(ctx, types.Filter{
				ComputerID: filter.ComputerID, Scope: filter.Scope, Status: filter.Status, Listed: filter.Listed,
				IDs: ids,
			})
			if err != nil {
				return types.Page{}, err
			}
			for _, item := range shared {
				byID[item.ID] = item
			}
		}
	}
	out := make([]types.Workspace, 0, len(byID))
	for _, item := range byID {
		if filter.Listed == nil && !item.Listed {
			continue
		}
		if !admin {
			if err := s.authorizeComputer(ctx, p, item.ComputerID); err != nil {
				continue
			}
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if out[i].Position != out[j].Position {
			return out[i].Position < out[j].Position
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	total := len(out)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return types.Page{Data: out[start:end], Page: page, PageSize: pageSize, Total: total}, nil
}

// Get returns one Workspace after authorization.
func (s *Service) Get(ctx context.Context, p Principal, id string) (*types.Workspace, error) {
	return s.Check(ctx, p, id, "read", "use")
}

// Create creates the Yao metadata claim and the Tai runtime workspace.
func (s *Service) Create(ctx context.Context, p Principal, req types.CreateRequest, opts CreateOptions) (*CreateResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req = normalizeCreate(req, p)
	if err := validateCreate(req); err != nil {
		return nil, err
	}
	if p.UserID == "" {
		return nil, ErrForbidden
	}
	computer, err := s.computer(ctx, req.ComputerID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeComputer(ctx, p, computer.ID); err != nil {
		return nil, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		return nil, err
	}
	owner := ownerKey(req.Scope, req.UserID, req.TeamID)
	opts.IdempotencyKey = IdempotencyKey(owner, opts.IdempotencyKey)
	if opts.IdempotencyKey != "" {
		existing, findErr := store.GetByIdempotency(ctx, opts.IdempotencyKey)
		if findErr == nil {
			return s.replayCreate(ctx, p, existing, opts, computer)
		}
		if !errors.Is(findErr, ErrNotFound) {
			return nil, findErr
		}
	}
	item := &types.Workspace{
		ID: NewWorkspaceID(), Name: req.Name, Description: req.Description,
		Scope: req.Scope, Visibility: req.Visibility, ComputerID: req.ComputerID,
		Status: types.StatusProvisioning, Listed: true, UserID: p.UserID, TeamID: p.TeamID,
		Metadata: internalMetadata(req.Metadata, map[string]any{"_provisioning_state": "creating", "_request_hash": opts.RequestHash}),
	}
	if err := store.Create(ctx, item, opts.IdempotencyKey, opts.RequestHash); err != nil {
		if opts.IdempotencyKey != "" {
			if existing, findErr := store.GetByIdempotency(ctx, opts.IdempotencyKey); findErr == nil {
				return s.replayCreate(ctx, p, existing, opts, computer)
			}
		}
		return nil, err
	}
	return s.provisionCreate(ctx, item, computer, opts)
}

func (s *Service) replayCreate(ctx context.Context, p Principal, existing *types.Workspace, opts CreateOptions, computer *computertypes.Computer) (*CreateResult, error) {
	if opts.RequestHash != "" && existing.Metadata != nil {
		if value, ok := existing.Metadata["_request_hash"].(string); ok && value != "" && value != opts.RequestHash {
			return nil, fmt.Errorf("%w: idempotency key reused with a different request", ErrConflict)
		}
	}
	if existing.Status == types.StatusArchived {
		return nil, ErrNotFound
	}
	state, _ := existing.Metadata["_provisioning_state"].(string)
	if existing.RemoteID != "" && (state == "" || state == "created") {
		return &CreateResult{Workspace: existing, Created: false}, nil
	}
	if state == "creating" || state == "unknown" {
		return nil, ErrNotReady
	}
	if state == "failed" && existing.RemoteID == "" {
		if err := s.authorizeComputer(ctx, p, computer.ID); err != nil {
			return nil, err
		}
		metadata := map[string]interface{}{}
		for key, value := range existing.Metadata {
			metadata[key] = value
		}
		metadata["_provisioning_state"] = "creating"
		fields := map[string]interface{}{"metadata": metadata}
		if err := s.storeOrErrUpdate(ctx, existing.ID, fields); err != nil {
			return nil, err
		}
		existing.Metadata = fields["metadata"].(map[string]interface{})
		return s.provisionCreate(ctx, existing, computer, opts)
	}
	return nil, ErrNotReady
}

func (s *Service) provisionCreate(ctx context.Context, item *types.Workspace, computer *computertypes.Computer, opts CreateOptions) (*CreateResult, error) {
	if s.runtime == nil {
		s.failProvision(ctx, item.ID, "runtime is not configured")
		return nil, fmt.Errorf("%w: runtime is not configured", ErrRuntimeUnavailable)
	}
	meta := taiws.Meta{Name: item.Name, Owner: ownerKey(item.Scope, item.UserID, item.TeamID)}
	remote, err := s.runtime.Create(ctx, computer.NodeID, meta)
	if err != nil {
		s.failProvision(ctx, item.ID, err.Error())
		return nil, err
	}
	serverMeta := externalMetadata(item.Metadata, map[string]any{"_provisioning_state": "created", "_request_hash": opts.RequestHash})
	fields := map[string]interface{}{
		"remote_id": remote.ID(), "status": types.StatusActive, "metadata": serverMeta,
	}
	if err := s.storeOrErrUpdate(ctx, item.ID, fields); err != nil {
		return nil, err
	}
	updated, err := s.storeOrErrGet(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	return &CreateResult{Workspace: updated, Created: true}, nil
}

func (s *Service) failProvision(ctx context.Context, id, message string) {
	if s == nil || s.store == nil {
		return
	}
	item, err := s.store.Get(context.Background(), id)
	if err != nil || item == nil {
		return
	}
	metadata := map[string]interface{}{}
	for key, value := range item.Metadata {
		metadata[key] = value
	}
	metadata["_provisioning_state"] = "failed"
	metadata["_last_error"] = message
	_ = s.store.Update(context.Background(), id, map[string]interface{}{"metadata": metadata})
}

func (s *Service) storeOrErrUpdate(ctx context.Context, id string, fields map[string]interface{}) error {
	store, err := s.storeOrErr()
	if err != nil {
		return err
	}
	return store.Update(ctx, id, fields)
}

func (s *Service) storeOrErrGet(ctx context.Context, id string) (*types.Workspace, error) {
	store, err := s.storeOrErr()
	if err != nil {
		return nil, err
	}
	return store.Get(ctx, id)
}

// Check returns a Workspace after verifying the requested permissions.
func (s *Service) Check(ctx context.Context, p Principal, id string, permissions ...string) (*types.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		return nil, err
	}
	item, err := store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, p, item, permissions...); err != nil {
		return nil, err
	}
	if err := s.authorizeComputer(ctx, p, item.ComputerID); err != nil {
		return nil, err
	}
	return item, nil
}

// Update updates mutable metadata and syncs the Tai name.
func (s *Service) Update(ctx context.Context, p Principal, id string, req types.UpdateRequest) (*types.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	item, err := s.Check(ctx, p, id, "manage")
	if err != nil {
		return nil, err
	}
	if req.Visibility != nil && !validVisibility(*req.Visibility) {
		return nil, fmt.Errorf("%w: invalid visibility", ErrInvalid)
	}
	fields := map[string]interface{}{}
	if req.Name != nil && *req.Name != "" && *req.Name != item.Name {
		if s.runtime != nil && item.RemoteID != "" {
			ws, err := s.openRuntime(ctx, item, "main")
			if err != nil {
				return nil, err
			}
			meta := ws.Meta()
			meta.Name = *req.Name
			if meta.Owner == "" {
				meta.Owner = ownerKey(item.Scope, item.UserID, item.TeamID)
			}
			if err := ws.UpdateMeta(ctx, meta); err != nil {
				_ = ws.Close()
				return nil, err
			}
			_ = ws.Close()
		}
		fields["name"] = *req.Name
	}
	if req.Description != nil {
		fields["description"] = *req.Description
	}
	if req.Visibility != nil {
		fields["visibility"] = *req.Visibility
	}
	if req.Position != nil {
		fields["position"] = *req.Position
	}
	if req.Pinned != nil {
		fields["pinned"] = *req.Pinned
	}
	if req.Listed != nil {
		fields["listed"] = *req.Listed
	}
	if req.Metadata != nil {
		fields["metadata"] = mergePublicMetadata(item.Metadata, req.Metadata)
	}
	if err := s.storeOrErrUpdate(ctx, id, fields); err != nil {
		if req.Name != nil && *req.Name != "" && s.runtime != nil && item.RemoteID != "" {
			if ws, openErr := s.openRuntime(ctx, item, "main"); openErr == nil {
				meta := ws.Meta()
				meta.Name = item.Name
				if meta.Owner == "" {
					meta.Owner = ownerKey(item.Scope, item.UserID, item.TeamID)
				}
				_ = ws.UpdateMeta(ctx, meta)
				_ = ws.Close()
			}
		}
		return nil, err
	}
	return s.storeOrErrGet(ctx, id)
}

// Delete deletes the runtime workspace first, then Yao metadata and grants.
func (s *Service) Delete(ctx context.Context, p Principal, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	item, err := s.Check(ctx, p, id, "delete", "manage")
	if err != nil {
		return err
	}
	if item.RemoteID != "" {
		if s.runtime == nil {
			return fmt.Errorf("%w: runtime is not configured", ErrRuntimeUnavailable)
		}
		if err := s.runtime.Delete(ctx, s.nodeID(ctx, item), item.RemoteID); err != nil && !errors.Is(err, ErrRuntimeMissing) {
			return err
		}
	}
	if s.access != nil {
		if err := s.access.RevokeWorkspaceGrants(ctx, p, id); err != nil {
			return err
		}
	}
	store, err := s.storeOrErr()
	if err != nil {
		return err
	}
	return store.Delete(ctx, id)
}

// Open returns a system-accessible Workspace FS handle after authorization.
func (s *Service) Open(ctx context.Context, p Principal, id string, opts OpenOptions) (*Handle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	permissions := []string{"read", "use", "write", "manage"}
	if opts.Mode == AccessWrite {
		permissions = []string{"write", "manage"}
	}
	item, err := s.Check(ctx, p, id, permissions...)
	if err != nil {
		return nil, err
	}
	return s.openHandle(ctx, item, opts)
}

// OpenSystem opens a Workspace for trusted in-process consumers.
func (s *Service) OpenSystem(ctx context.Context, id string, opts OpenOptions) (*Handle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		return nil, err
	}
	item, err := store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.openHandle(ctx, item, opts)
}

// OpenFS is the narrow provider used by non-HTTP modules.
func (s *Service) OpenFS(ctx context.Context, p Principal, id string, opts OpenOptions) (*Handle, error) {
	return s.Open(ctx, p, id, opts)
}

func (s *Service) openHandle(ctx context.Context, item *types.Workspace, opts OpenOptions) (*Handle, error) {
	if item.RemoteID == "" {
		return nil, ErrNotReady
	}
	branch := opts.Branch
	if branch == "" {
		branch = "main"
	}
	ws, err := s.openRuntime(ctx, item, branch)
	if err != nil {
		return nil, err
	}
	return &Handle{Workspace: ws, Info: item}, nil
}

func (s *Service) openRuntime(ctx context.Context, item *types.Workspace, branch string) (taiws.Workspace, error) {
	if s.runtime == nil {
		return nil, fmt.Errorf("%w: runtime is not configured", ErrRuntimeUnavailable)
	}
	computer, err := s.computer(ctx, item.ComputerID)
	if err != nil {
		return nil, err
	}
	ws, err := s.runtime.Open(ctx, computer.NodeID, item.RemoteID, branch)
	if err != nil {
		return nil, err
	}
	return ws, nil
}

func (s *Service) computer(ctx context.Context, computerID string) (*computertypes.Computer, error) {
	if s.computers == nil {
		return nil, fmt.Errorf("%w: Computer reader is not configured", ErrRuntimeUnavailable)
	}
	item, err := s.computers.Get(ctx, computerID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, ErrNotFound
	}
	return item, nil
}

func (s *Service) nodeID(ctx context.Context, item *types.Workspace) string {
	computer, err := s.computer(ctx, item.ComputerID)
	if err != nil {
		return ""
	}
	return computer.NodeID
}

func (s *Service) authorize(ctx context.Context, p Principal, item *types.Workspace, permissions ...string) error {
	if p.System {
		return nil
	}
	if item != nil && item.UserID != "" && item.UserID == p.UserID {
		return nil
	}
	if s.access != nil && s.access.IsAdmin(ctx, p) {
		return nil
	}
	if s.access == nil {
		return ErrForbidden
	}
	return s.access.AuthorizeWorkspace(ctx, p, item, permissions...)
}

func (s *Service) authorizeComputer(ctx context.Context, p Principal, computerID string) error {
	if p.System {
		return nil
	}
	item, err := s.computer(ctx, computerID)
	if err != nil {
		return err
	}
	if item.UserID != "" && item.UserID == p.UserID {
		return nil
	}
	if s.access == nil {
		return nil
	}
	if s.access.IsAdmin(ctx, p) {
		return nil
	}
	return s.access.AuthorizeComputer(ctx, p, computerID, "use")
}

// CountByComputer counts Workspaces for a Computer.
func (s *Service) CountByComputer(ctx context.Context, computerID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		return 0, err
	}
	items, err := store.List(ctx, types.Filter{ComputerID: computerID})
	return len(items), err
}

// DeleteByComputer cascades Workspace cleanup during Computer deletion.
func (s *Service) DeleteByComputer(ctx context.Context, p Principal, computerID string, opts types.CascadeOptions) (types.DeleteResult, error) {
	if err := ctx.Err(); err != nil {
		return types.DeleteResult{}, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		return types.DeleteResult{}, err
	}
	items, err := store.List(ctx, types.Filter{ComputerID: computerID})
	if err != nil {
		return types.DeleteResult{}, err
	}
	out := types.DeleteResult{}
	for _, item := range items {
		result := types.DeleteResult{Deleted: 1}
		if item.RemoteID != "" && !opts.SkipRuntime {
			if s.runtime == nil {
				result.RuntimeFailed = 1
			} else if nodeID := s.nodeID(ctx, &item); nodeID != "" {
				if err := s.runtime.Delete(ctx, nodeID, item.RemoteID); err != nil && !errors.Is(err, ErrRuntimeMissing) {
					result.RuntimeFailed = 1
				}
			} else {
				result.RuntimeFailed = 1
			}
		}
		if s.access != nil {
			if err := s.access.RevokeWorkspaceGrants(ctx, p, item.ID); err != nil {
				return out, fmt.Errorf("revoke workspace grants %s: %w", item.ID, err)
			}
			result.GrantsRevoked = 1
		}
		if err := store.Delete(ctx, item.ID); err != nil {
			return out, err
		}
		out.Deleted += result.Deleted
		out.RuntimeFailed += result.RuntimeFailed
		out.GrantsRevoked += result.GrantsRevoked
	}
	return out, nil
}

func normalizeCreate(req types.CreateRequest, p Principal) types.CreateRequest {
	if req.Scope == "" {
		req.Scope = types.ScopeUser
	}
	if req.Visibility == "" {
		req.Visibility = types.VisibilityPrivate
	}
	if req.Scope == types.ScopeTeam {
		req.TeamID = p.TeamID
	} else {
		req.TeamID = ""
	}
	req.UserID = p.UserID
	return req
}

func uniqueIDs(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

func paginateWorkspaces(items []types.Workspace, filter types.Filter, page, pageSize int) types.Page {
	out := make([]types.Workspace, 0, len(items))
	for _, item := range items {
		if filter.Listed == nil && !item.Listed {
			continue
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if out[i].Position != out[j].Position {
			return out[i].Position < out[j].Position
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	total := len(out)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return types.Page{Data: out[start:end], Page: page, PageSize: pageSize, Total: total}
}

// IdempotencyKey normalizes a caller-supplied key for a workspace owner.
func IdempotencyKey(owner, raw string) string {
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(owner + "\n" + raw))
	return hex.EncodeToString(sum[:])
}

func validateCreate(req types.CreateRequest) error {
	if strings.TrimSpace(req.Name) == "" {
		return fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if len(req.Name) > 128 {
		return fmt.Errorf("%w: name is too long", ErrInvalid)
	}
	if strings.TrimSpace(req.ComputerID) == "" {
		return fmt.Errorf("%w: computer_id is required", ErrInvalid)
	}
	if req.Scope != types.ScopeUser && req.Scope != types.ScopeTeam {
		return fmt.Errorf("%w: invalid scope", ErrInvalid)
	}
	if req.Scope == types.ScopeTeam && req.TeamID == "" {
		return fmt.Errorf("%w: team context is required", ErrInvalid)
	}
	if !validVisibility(req.Visibility) {
		return fmt.Errorf("%w: invalid visibility", ErrInvalid)
	}
	return nil
}

func validVisibility(value string) bool {
	return value == types.VisibilityPrivate || value == types.VisibilityShared
}

func ownerKey(scope, userID, teamID string) string {
	if scope == types.ScopeTeam {
		return "team:" + teamID
	}
	return "user:" + userID
}

func internalMetadata(base map[string]any, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		if !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func externalMetadata(base map[string]any, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		if !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func mergePublicMetadata(base, update map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		if !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	for k, v := range update {
		if !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	return out
}

// RequestHash returns the canonical create request hash.
func RequestHash(req types.CreateRequest) string {
	payload := map[string]interface{}{
		"name": req.Name, "description": req.Description, "scope": req.Scope,
		"visibility": req.Visibility, "computer_id": req.ComputerID, "metadata": req.Metadata,
	}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
