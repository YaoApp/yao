package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yaoapp/kun/log"
	"github.com/yaoapp/kun/maps"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
	commontypes "github.com/yaoapp/yao/modules/types"
)

// Options configures an approval service.
type Options struct {
	Flows     FlowStore
	Requests  RequestStore
	Computers ComputerReader
	Teams     TeamDirectory
	Grants    GrantWriter
	Events    EventPublisher
	Now       func() time.Time
	IDs       IDGenerator
}

// Service implements the approval domain.
type Service struct {
	flows     FlowStore
	requests  RequestStore
	computers ComputerReader
	teams     TeamDirectory
	grants    GrantWriter
	events    EventPublisher
	now       func() time.Time
	ids       IDGenerator
	locks     sync.Map
}

// NewService builds a service using production stores for any nil option.
func NewService(opts Options) *Service {
	if opts.Flows == nil {
		opts.Flows = NewModelFlowStore()
	}
	if opts.Requests == nil {
		opts.Requests = NewModelRequestStore()
	}
	if opts.Grants == nil {
		if g := grant.New(); g != nil {
			opts.Grants = g
		}
	}
	if opts.Events == nil {
		opts.Events = defaultEventPublisher{}
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	if opts.IDs == nil {
		opts.IDs = defaultIDs{}
	}
	return &Service{
		flows: opts.Flows, requests: opts.Requests, computers: opts.Computers, teams: opts.Teams,
		grants: opts.Grants, events: opts.Events, now: opts.Now, ids: opts.IDs,
	}
}

// New creates a production service using loaded models.
func New() *Service { return NewService(Options{}) }

// Bootstrap ensures the default flow exists.
func (s *Service) Bootstrap(ctx context.Context) error {
	if s == nil || s.flows == nil {
		return fmt.Errorf("%w: flow store is not configured", ErrFlowInvalid)
	}
	return EnsureDefaultFlows(ctx, s.flows)
}

func (s *Service) nowTime() time.Time {
	if s == nil || s.now == nil {
		return time.Now().UTC()
	}
	return s.now().UTC()
}

func (s *Service) lock(id string) func() {
	if s == nil {
		return func() {}
	}
	value, _ := s.locks.LoadOrStore(id, &sync.Mutex{})
	mutex := value.(*sync.Mutex)
	mutex.Lock()
	return mutex.Unlock
}

// Create creates a pending or auto-approved computer.share request.
func (s *Service) Create(ctx context.Context, actor Actor, req CreateRequest) (*ApprovalDTO, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(actor.UserID) == "" {
		return nil, ErrForbidden
	}
	if err := validateCreateShape(req); err != nil {
		return nil, err
	}
	computer, err := s.computers.Get(ctx, req.TargetID)
	if err != nil || computer == nil {
		return nil, fmt.Errorf("%w: %v", ErrComputerNotFound, err)
	}
	if computer.UserID != actor.UserID {
		return nil, ErrForbidden
	}
	if strings.TrimSpace(computer.TeamID) == "" {
		return nil, ErrTeamRequired
	}
	if req.TeamID != "" && req.TeamID != computer.TeamID {
		return nil, fmt.Errorf("%w: team_id does not match computer", ErrInvalid)
	}
	payload, err := validateSharePayload(ctx, s.teams, computer.TeamID, actor.UserID, req.Payload)
	if err != nil {
		return nil, err
	}
	filter := RequestFilter{TargetType: req.TargetType, TargetID: req.TargetID, RequestType: req.RequestType, Action: req.Action, Status: StatusPending}
	existing, _, err := s.requests.List(ctx, filter)
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		return nil, ErrAlreadyPending
	}
	flow, err := s.flows.ResolveActive(ctx, FlowKey{TargetType: req.TargetType, RequestType: req.RequestType, Action: req.Action}, computer.TeamID)
	if err != nil {
		if errors.Is(err, ErrFlowNotFound) {
			return nil, ErrFlowNotFound
		}
		return nil, err
	}
	NormalizeFlow(flow)
	if err := ValidateFlow(flow); err != nil {
		return nil, err
	}
	if len(flow.Steps) != 1 {
		return nil, fmt.Errorf("%w: only single-step flows are supported", ErrApproverUnsupported)
	}
	step := flow.Steps[0]
	resolved, err := resolveStepApprovers(ctx, s.teams, computer.TeamID, step, actor.UserID)
	if err != nil {
		return nil, err
	}
	if err := validateStepCapacity(step, resolved.Approvers); err != nil {
		return nil, err
	}
	snapshot := SnapshotFlow(flow)
	now := s.nowTime()
	task := &ApprovalRequest{
		ID:               s.ids.ApprovalID(),
		TargetType:       req.TargetType,
		TargetID:         req.TargetID,
		RequestType:      req.RequestType,
		Action:           req.Action,
		Status:           StatusPending,
		RequestedBy:      actor.UserID,
		TeamID:           computer.TeamID,
		CurrentStep:      1,
		CurrentApprovers: append([]string{}, resolved.Approvers...),
		Flow:             snapshot,
		History:          []HistoryEntry{},
		Payload:          payload,
		FlowID:           flow.ID,
		FlowSlug:         flow.Slug,
		FlowVersion:      flow.Version,
		Revision:         0,
		PendingKey:       pendingKey(req.TargetType, req.TargetID, req.RequestType, req.Action),
		Metadata:         map[string]any{},
		I18n:             map[string]any{},
	}
	if flow.ExpiresIn != nil && *flow.ExpiresIn > 0 {
		expires := now.Add(time.Duration(*flow.ExpiresIn) * time.Second)
		task.ExpiresAt = &expires
	}
	if err := s.requests.Create(ctx, task); err != nil {
		if isUniqueErr(err) {
			return nil, ErrAlreadyPending
		}
		return nil, err
	}
	if resolved.Auto {
		if _, err := s.finalize(ctx, task, actor.UserID, true); err != nil {
			deleteErr := s.requests.Delete(ctx, task.ID)
			if deleteErr != nil {
				return nil, fmt.Errorf("%w: %v (delete failed: %v)", ErrRollbackFailed, err, deleteErr)
			}
			return nil, err
		}
		approved, err := s.requests.Get(ctx, task.ID)
		if err != nil {
			return nil, err
		}
		s.publish(ctx, EventTypeRequested, approved, "")
		s.publish(ctx, EventTypeApproved, approved, "")
		return buildDTO(approved, computer.Name), nil
	}
	created, err := s.requests.Get(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	s.publish(ctx, EventTypeRequested, created, "")
	return buildDTO(created, computer.Name), nil
}

// Get returns one visible request.
func (s *Service) Get(ctx context.Context, actor Actor, id string) (*ApprovalDTO, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	task, err := s.requests.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !canView(task, actor) {
		return nil, ErrForbidden
	}
	return buildDTO(task, s.targetName(ctx, task)), nil
}

// List returns visible requests.
func (s *Service) List(ctx context.Context, actor Actor, filter RequestFilter) (commontypes.Page[ApprovalDTO], error) {
	if err := s.ready(); err != nil {
		return commontypes.EmptyPage[ApprovalDTO](filter.Page, filter.PageSize), err
	}
	if strings.TrimSpace(actor.UserID) == "" {
		return commontypes.EmptyPage[ApprovalDTO](filter.Page, filter.PageSize), ErrForbidden
	}
	page := filter.Pagination.Normalize()
	filter.Pagination = commontypes.Pagination{}
	if !actor.IsAdmin && filter.RequestedBy != "" && filter.RequestedBy != actor.UserID {
		filter.RequestedBy = actor.UserID
	}
	rows, _, err := s.requests.List(ctx, filter)
	if err != nil {
		return commontypes.EmptyPage[ApprovalDTO](page.Page, page.PageSize), err
	}
	visible := make([]*ApprovalRequest, 0, len(rows))
	for _, task := range rows {
		if canView(task, actor) {
			visible = append(visible, task)
		}
	}
	sort.SliceStable(visible, func(i, j int) bool {
		if visible[i].CreatedAt.Equal(visible[j].CreatedAt) {
			return visible[i].ID > visible[j].ID
		}
		return visible[i].CreatedAt.After(visible[j].CreatedAt)
	})
	total := len(visible)
	start := page.Offset()
	if start > total {
		start = total
	}
	end := start + page.PageSize
	if end > total {
		end = total
	}
	pageTasks := visible[start:end]
	names := s.targetNames(ctx, pageTasks)
	items := make([]ApprovalDTO, 0, len(pageTasks))
	for _, task := range pageTasks {
		targetName := ""
		if task.TargetType == TargetTypeComputer {
			targetName = names[task.TargetID]
		}
		items = append(items, *buildDTO(task, targetName))
	}
	return commontypes.NewPage(items, total, page.Page, page.PageSize), nil
}

// Decide approves or rejects one request.
func (s *Service) Decide(ctx context.Context, actor Actor, id string, decision DecisionRequest) (*ApprovalDTO, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if decision.Decision != DecisionApprove && decision.Decision != DecisionReject {
		return nil, fmt.Errorf("%w: invalid decision", ErrInvalid)
	}
	if len(strings.TrimSpace(decision.Reason)) > 500 {
		return nil, fmt.Errorf("%w: reason is too long", ErrInvalid)
	}
	unlock := s.lock(id)
	defer unlock()
	task, err := s.requests.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if task.FinalizingAt != nil {
		return nil, ErrFinalizing
	}
	if task.Status != StatusPending {
		return nil, ErrNotPending
	}
	if !containsString(task.CurrentApprovers, actor.UserID) {
		return nil, ErrForbidden
	}
	flow := task.Flow
	if flow == nil || task.CurrentStep < 1 || task.CurrentStep > len(flow.Steps) {
		return nil, fmt.Errorf("%w: flow snapshot is missing", ErrFlowInvalid)
	}
	step := flow.Steps[task.CurrentStep-1]
	if step.ApproverType != ApproverTeamOwner {
		return nil, ErrApproverUnsupported
	}
	if s.teams == nil {
		return nil, ErrNoApprovers
	}
	isOwner, err := s.teams.IsTeamOwner(ctx, task.TeamID, actor.UserID)
	if err != nil || !isOwner {
		return nil, ErrForbidden
	}
	now := s.nowTime()
	if decision.Decision == DecisionReject {
		history := append(task.History, HistoryEntry{
			StepNo: task.CurrentStep, StepName: step.Name, Decision: DecisionReject,
			ActorType: ActorTypeUser, ActorID: actor.UserID, ActorRole: ActorRoleTeamOwner,
			Reason: decision.Reason, At: now, Revision: task.Revision + 1,
		})
		updated, err := s.cas(ctx, task, RequestWhere{ID: task.ID, Status: StatusPending, Revision: intPtr(task.Revision), FinalizingAtIsNull: true}, maps.MapStrAny{
			"status":      StatusRejected,
			"history":     history,
			"decided_at":  now,
			"decided_by":  actor.UserID,
			"pending_key": nil,
			"revision":    task.Revision + 1,
		})
		if err != nil {
			return nil, err
		}
		s.publish(ctx, EventTypeRejected, updated, decision.Reason)
		return buildDTO(updated, s.targetName(ctx, updated)), nil
	}
	if step.Mode != ModeAny {
		return nil, ErrApproverUnsupported
	}
	if task.CurrentStep < len(flow.Steps) {
		next := flow.Steps[task.CurrentStep]
		resolved, err := resolveStepApprovers(ctx, s.teams, task.TeamID, next, task.RequestedBy)
		if err != nil {
			return nil, err
		}
		if err := validateStepCapacity(next, resolved.Approvers); err != nil {
			return nil, err
		}
		history := append(task.History, HistoryEntry{
			StepNo: task.CurrentStep, StepName: step.Name, Decision: DecisionApprove,
			ActorType: ActorTypeUser, ActorID: actor.UserID, ActorRole: ActorRoleTeamOwner,
			At: now, Revision: task.Revision + 1,
		})
		updated, err := s.cas(ctx, task, RequestWhere{ID: task.ID, Status: StatusPending, Revision: intPtr(task.Revision), FinalizingAtIsNull: true}, maps.MapStrAny{
			"current_step":      task.CurrentStep + 1,
			"current_approvers": resolved.Approvers,
			"history":           history,
			"revision":          task.Revision + 1,
		})
		if err != nil {
			return nil, err
		}
		return buildDTO(updated, s.targetName(ctx, updated)), nil
	}
	updated, err := s.finalize(ctx, task, actor.UserID, false)
	if err != nil {
		return nil, err
	}
	s.publish(ctx, EventTypeApproved, updated, "")
	return buildDTO(updated, s.targetName(ctx, updated)), nil
}

// Cancel cancels a pending request.
func (s *Service) Cancel(ctx context.Context, actor Actor, id string, reason string) (*ApprovalDTO, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(reason)) > 500 {
		return nil, fmt.Errorf("%w: reason is too long", ErrInvalid)
	}
	unlock := s.lock(id)
	defer unlock()
	task, err := s.requests.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if task.FinalizingAt != nil {
		return nil, ErrFinalizing
	}
	if task.Status != StatusPending {
		return nil, ErrNotPending
	}
	if task.RequestedBy != actor.UserID && !actor.IsAdmin {
		return nil, ErrForbidden
	}
	now := s.nowTime()
	history := append(task.History, HistoryEntry{
		StepNo: task.CurrentStep, StepName: stepName(task), Decision: DecisionCancel,
		ActorType: ActorTypeUser, ActorID: actor.UserID, ActorRole: ActorRoleRequester,
		Reason: reason, At: now, Revision: task.Revision + 1,
	})
	updated, err := s.cas(ctx, task, RequestWhere{ID: task.ID, Status: StatusPending, Revision: intPtr(task.Revision), FinalizingAtIsNull: true}, maps.MapStrAny{
		"status":      StatusCancelled,
		"history":     history,
		"decided_at":  now,
		"decided_by":  actor.UserID,
		"pending_key": nil,
		"revision":    task.Revision + 1,
	})
	if err != nil {
		return nil, err
	}
	s.publish(ctx, EventTypeCancelled, updated, reason)
	return buildDTO(updated, s.targetName(ctx, updated)), nil
}

// ExpireDue expires pending requests whose TTL passed.
func (s *Service) ExpireDue(ctx context.Context, now time.Time, limit int) (int, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	due, err := s.requests.ListDue(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, task := range due {
		updated, err := s.cas(ctx, task, RequestWhere{ID: task.ID, Status: StatusPending, Revision: intPtr(task.Revision), FinalizingAtIsNull: true}, maps.MapStrAny{
			"status":      StatusExpired,
			"history":     append(task.History, HistoryEntry{StepNo: task.CurrentStep, StepName: stepName(task), Decision: DecisionExpire, ActorType: ActorTypeSystem, ActorID: ActorRoleSystem, ActorRole: ActorRoleSystem, At: s.nowTime(), Revision: task.Revision + 1}),
			"decided_at":  s.nowTime(),
			"decided_by":  ActorRoleSystem,
			"pending_key": nil,
			"revision":    task.Revision + 1,
		})
		if err != nil {
			continue
		}
		count++
		s.publish(ctx, EventTypeExpired, updated, "")
	}
	return count, nil
}

// RunSweeper runs ExpireDue until ctx is done.
func (s *Service) safeExpireDue(ctx context.Context) {
	defer func() {
		if recovered := recover(); recovered != nil {
			// A sweeper must never take down the API process during model reload.
			log.Error("approval sweeper panic recovered: %v", recovered)
		}
	}()
	if _, err := s.ExpireDue(ctx, s.nowTime(), 100); err != nil {
		log.Debug("approval sweeper skipped: %v", err)
	}
}

func (s *Service) RunSweeper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.safeExpireDue(ctx)
		}
	}
}

func (s *Service) ready() error {
	if s == nil || s.requests == nil || s.flows == nil || s.computers == nil || s.grants == nil {
		return fmt.Errorf("%w: service is not fully configured", ErrInvalid)
	}
	return nil
}

func (s *Service) cas(ctx context.Context, task *ApprovalRequest, where RequestWhere, row maps.MapStrAny) (*ApprovalRequest, error) {
	affected, err := s.requests.UpdateWhere(ctx, where, row)
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		latest, getErr := s.requests.Get(ctx, task.ID)
		if getErr == nil {
			if latest.FinalizingAt != nil {
				return nil, ErrFinalizing
			}
			if latest.Status != StatusPending {
				return nil, ErrNotPending
			}
		}
		return nil, ErrConflict
	}
	return s.requests.Get(ctx, task.ID)
}

func (s *Service) finalize(ctx context.Context, task *ApprovalRequest, actorID string, auto bool) (*ApprovalRequest, error) {
	now := s.nowTime()
	// 1. Claim finalization without changing status.
	claimRev := task.Revision + 1
	affected, err := s.requests.UpdateWhere(ctx, RequestWhere{ID: task.ID, Status: StatusPending, Revision: intPtr(task.Revision), FinalizingAtIsNull: true}, maps.MapStrAny{
		"finalizing_at": now,
		"revision":      claimRev,
	})
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		latest, getErr := s.requests.Get(ctx, task.ID)
		if getErr == nil {
			if latest.FinalizingAt != nil {
				return nil, ErrFinalizing
			}
			if latest.Status != StatusPending {
				return nil, ErrNotPending
			}
		}
		return nil, ErrConflict
	}
	task.Revision = claimRev
	changes := []grant.Change{}
	visibilityChanged := false
	var previousVisibility string
	computer, err := s.computers.Get(ctx, task.TargetID)
	if err != nil || computer == nil {
		s.clearClaimBestEffort(ctx, task, claimRev)
		return nil, fmt.Errorf("%w: %v", ErrComputerNotFound, err)
	}
	if err := s.ensureGrants(ctx, task, computer, &changes); err != nil {
		rbErr := s.rollbackChanges(ctx, changes, computer, false, "")
		s.clearClaimBestEffort(ctx, task, claimRev)
		if rbErr != nil {
			return nil, rbErr
		}
		return nil, err
	}
	visibility, err := shareVisibility(task.Payload)
	if err != nil {
		rbErr := s.rollbackChanges(ctx, changes, computer, false, "")
		s.clearClaimBestEffort(ctx, task, claimRev)
		if rbErr != nil {
			return nil, rbErr
		}
		return nil, err
	}
	previousVisibility = computer.Visibility
	if visibility != "" && visibility != computer.Visibility {
		if _, err := s.computers.SetVisibility(ctx, computer.ID, visibility); err != nil {
			rbErr := s.rollbackChanges(ctx, changes, computer, false, "")
			s.clearClaimBestEffort(ctx, task, claimRev)
			if rbErr != nil {
				return nil, rbErr
			}
			return nil, err
		}
		visibilityChanged = true
	}
	step := currentStep(task)
	entry := HistoryEntry{
		StepNo: task.CurrentStep, StepName: step.Name, Decision: DecisionApprove,
		ActorType: ActorTypeUser, ActorID: actorID, At: now, Revision: claimRev + 1, Auto: auto,
	}
	entry.ActorRole = ActorRoleTeamOwner
	finalRow := maps.MapStrAny{
		"status":            StatusApproved,
		"current_approvers": []string{},
		"history":           append(task.History, entry),
		"decided_at":        now,
		"decided_by":        actorID,
		"finalizing_at":     nil,
		"pending_key":       nil,
		"revision":          claimRev + 1,
	}
	affected, err = s.requests.UpdateWhere(ctx, RequestWhere{ID: task.ID, Status: StatusPending, Revision: intPtr(claimRev), FinalizingAtNotNull: true}, finalRow)
	if err != nil || affected == 0 {
		rbErr := s.rollbackChanges(ctx, changes, computer, visibilityChanged, previousVisibility)
		s.clearClaimBestEffort(ctx, task, claimRev)
		if rbErr != nil {
			return nil, rbErr
		}
		if err != nil {
			return nil, err
		}
		return nil, ErrConflict
	}
	// Reload history/decided fields from the database.
	approved, err := s.requests.Get(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	return approved, nil
}

func (s *Service) ensureGrants(ctx context.Context, task *ApprovalRequest, computer *computertypes.Computer, changes *[]grant.Change) error {
	targets, err := grantTargets(task.Payload, computer)
	if err != nil {
		return err
	}
	for _, target := range targets {
		change, err := s.grants.EnsureActive(ctx, grant.GrantInput{
			ResourceType:      grant.ResourceComputer,
			ResourceID:        computer.ID,
			SubjectType:       target.SubjectType,
			SubjectID:         target.SubjectID,
			Permissions:       []string{grant.PermissionUse},
			ApprovalRequestID: task.ID,
			GrantedBy:         task.RequestedBy,
			Metadata:          map[string]any{"approval_id": task.ID},
		})
		if err != nil {
			return err
		}
		*changes = append(*changes, change)
	}
	return nil
}

func (s *Service) rollbackChanges(ctx context.Context, changes []grant.Change, computer *computertypes.Computer, visibilityChanged bool, previousVisibility string) error {
	for index := len(changes) - 1; index >= 0; index-- {
		if err := s.grants.Rollback(ctx, changes[index]); err != nil {
			return fmt.Errorf("%w: %v", ErrRollbackFailed, err)
		}
	}
	if visibilityChanged && computer != nil {
		current, err := s.computers.Get(ctx, computer.ID)
		if err == nil && current != nil && current.Visibility != previousVisibility {
			if _, err := s.computers.SetVisibility(ctx, computer.ID, previousVisibility); err != nil {
				return fmt.Errorf("%w: %v", ErrRollbackFailed, err)
			}
		}
	}
	return nil
}

func (s *Service) clearClaimBestEffort(ctx context.Context, task *ApprovalRequest, claimRev int) {
	if err := s.clearClaim(ctx, task, claimRev); err != nil {
		log.Error("approval: clear finalization claim failed for %s: %v", task.ID, err)
	}
}

func (s *Service) clearClaim(ctx context.Context, task *ApprovalRequest, revision int) error {
	_, err := s.requests.UpdateWhere(ctx, RequestWhere{ID: task.ID, Status: StatusPending, Revision: intPtr(revision), FinalizingAtNotNull: true}, maps.MapStrAny{
		"finalizing_at": nil,
		"revision":      revision + 1,
	})
	return err
}

func (s *Service) publish(ctx context.Context, eventType string, task *ApprovalRequest, reason string) {
	if s.events == nil || task == nil {
		return
	}
	s.events.Publish(ctx, eventType, eventPayload(task, reason))
}

func (s *Service) targetName(ctx context.Context, task *ApprovalRequest) string {
	if task == nil || task.TargetType != TargetTypeComputer || task.TargetID == "" || s == nil || s.computers == nil {
		return ""
	}
	computer, err := s.computers.Get(ctx, task.TargetID)
	if err != nil || computer == nil {
		return ""
	}
	return computer.Name
}

func (s *Service) targetNames(ctx context.Context, tasks []*ApprovalRequest) map[string]string {
	names := make(map[string]string)
	for _, task := range tasks {
		if task == nil || task.TargetType != TargetTypeComputer || task.TargetID == "" {
			continue
		}
		if _, ok := names[task.TargetID]; ok {
			continue
		}
		names[task.TargetID] = s.targetName(ctx, task)
	}
	return names
}

func buildDTO(task *ApprovalRequest, targetName string) *ApprovalDTO {
	if task == nil {
		return nil
	}
	var teamID *string
	if task.TeamID != "" {
		value := task.TeamID
		teamID = &value
	}
	history := task.History
	if history == nil {
		history = []HistoryEntry{}
	}
	approvers := task.CurrentApprovers
	if approvers == nil {
		approvers = []string{}
	}
	payload := task.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	reason := ""
	for index := len(history) - 1; index >= 0; index-- {
		if (history[index].Decision == DecisionReject || history[index].Decision == DecisionCancel) && history[index].Reason != "" {
			reason = history[index].Reason
			break
		}
	}
	return &ApprovalDTO{
		ID: task.ID, TargetType: task.TargetType, TargetID: task.TargetID, TargetName: targetName,
		RequestType: task.RequestType, Action: task.Action, Status: task.Status,
		RequestedBy: task.RequestedBy, TeamID: teamID, FlowSlug: task.FlowSlug,
		FlowVersion: task.FlowVersion, CurrentStep: task.CurrentStep,
		CurrentApprovers: approvers, Payload: payload, History: history,
		ExpiresAt: task.ExpiresAt, DecidedAt: task.DecidedAt, DecidedBy: task.DecidedBy,
		DecisionReason: reason, CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt, I18n: task.I18n,
	}
}

func canView(task *ApprovalRequest, actor Actor) bool {
	if task == nil || strings.TrimSpace(actor.UserID) == "" {
		return false
	}
	if actor.IsAdmin || task.RequestedBy == actor.UserID || containsString(task.CurrentApprovers, actor.UserID) {
		return true
	}
	for _, entry := range task.History {
		if entry.ActorID == actor.UserID {
			return true
		}
	}
	return false
}

func validateCreateShape(req CreateRequest) error {
	if req.TargetType != TargetTypeComputer || req.RequestType != RequestTypeShare || req.Action != ActionGrant {
		return fmt.Errorf("%w: unsupported target/request/action", ErrInvalid)
	}
	if strings.TrimSpace(req.TargetID) == "" {
		return fmt.Errorf("%w: target_id is required", ErrInvalid)
	}
	return nil
}

func validateSharePayload(ctx context.Context, teams TeamDirectory, teamID, requester string, raw map[string]any) (map[string]any, error) {
	var payload struct {
		Visibility string   `json:"visibility"`
		MemberIDs  []string `json:"member_ids"`
		Reason     string   `json:"reason"`
	}
	if err := decodeJSON(raw, &payload); err != nil {
		return nil, fmt.Errorf("%w: invalid payload: %v", ErrPayloadInvalid, err)
	}
	payload.Visibility = strings.TrimSpace(payload.Visibility)
	if payload.Visibility != computertypes.VisibilityTeam && payload.Visibility != computertypes.VisibilityMembers {
		return nil, fmt.Errorf("%w: visibility must be team or members", ErrPayloadInvalid)
	}
	if len([]rune(payload.Reason)) > 500 {
		return nil, fmt.Errorf("%w: reason is too long", ErrPayloadInvalid)
	}
	members := uniqueStrings(payload.MemberIDs)
	if len(members) > 100 {
		return nil, fmt.Errorf("%w: too many member_ids", ErrPayloadInvalid)
	}
	if payload.Visibility == computertypes.VisibilityMembers && len(members) == 0 {
		return nil, fmt.Errorf("%w: member_ids are required", ErrPayloadInvalid)
	}
	if payload.Visibility == computertypes.VisibilityTeam {
		members = []string{}
	}
	for _, member := range members {
		if member == requester {
			return nil, fmt.Errorf("%w: requester cannot be a member target", ErrPayloadInvalid)
		}
		if teams == nil {
			return nil, fmt.Errorf("%w: team directory is not configured", ErrTeamRequired)
		}
		ok, err := teams.IsTeamMember(ctx, teamID, member)
		if err != nil || !ok {
			return nil, fmt.Errorf("%w: member %s is not an active team member", ErrPayloadInvalid, member)
		}
	}
	return map[string]any{"visibility": payload.Visibility, "member_ids": members, "reason": payload.Reason}, nil
}

func shareVisibility(payload map[string]any) (string, error) {
	var value struct {
		Visibility string `json:"visibility"`
	}
	if err := decodeJSON(payload, &value); err != nil {
		return "", err
	}
	if value.Visibility != computertypes.VisibilityTeam && value.Visibility != computertypes.VisibilityMembers {
		return "", fmt.Errorf("%w: invalid visibility", ErrInvalid)
	}
	return value.Visibility, nil
}

type grantTarget struct{ SubjectType, SubjectID string }

func grantTargets(payload map[string]any, computer *computertypes.Computer) ([]grantTarget, error) {
	if computer == nil {
		return nil, ErrComputerNotFound
	}
	var value struct {
		Visibility string   `json:"visibility"`
		MemberIDs  []string `json:"member_ids"`
	}
	if err := decodeJSON(payload, &value); err != nil {
		return nil, err
	}
	switch value.Visibility {
	case computertypes.VisibilityTeam:
		return []grantTarget{{SubjectType: grant.SubjectTeam, SubjectID: computer.TeamID}}, nil
	case computertypes.VisibilityMembers:
		targets := make([]grantTarget, 0, len(value.MemberIDs))
		for _, member := range uniqueStrings(value.MemberIDs) {
			targets = append(targets, grantTarget{SubjectType: grant.SubjectUser, SubjectID: member})
		}
		if len(targets) == 0 {
			return nil, fmt.Errorf("%w: member targets are empty", ErrInvalid)
		}
		return targets, nil
	default:
		return nil, fmt.Errorf("%w: invalid visibility", ErrInvalid)
	}
}

func currentStep(task *ApprovalRequest) FlowStep {
	if task == nil || task.Flow == nil || task.CurrentStep < 1 || task.CurrentStep > len(task.Flow.Steps) {
		return FlowStep{}
	}
	return task.Flow.Steps[task.CurrentStep-1]
}

func stepName(task *ApprovalRequest) string {
	step := currentStep(task)
	if step.Name == "" {
		return "Approval"
	}
	return step.Name
}

func pendingKey(targetType, targetID, requestType, action string) string {
	raw, _ := json.Marshal([]string{targetType, targetID, requestType, action})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func isUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique") || strings.Contains(message, "duplicate key") || strings.Contains(message, "constraint")
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func uniqueStrings(values []string) []string {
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

func intPtr(value int) *int { return &value }
