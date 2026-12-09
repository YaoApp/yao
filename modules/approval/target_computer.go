package approval

import (
	"context"
	"fmt"
	"strings"

	computertypes "github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/modules/grant"
)

type computerTarget struct {
	computer *computertypes.Computer
}

func (t *computerTarget) Type() string    { return TargetTypeComputer }
func (t *computerTarget) ID() string      { return t.computer.ID }
func (t *computerTarget) Name() string    { return t.computer.Name }
func (t *computerTarget) TeamID() string  { return t.computer.TeamID }
func (t *computerTarget) OwnerID() string { return t.computer.UserID }

// ComputerTargetAdapter adapts Computer share behavior to the approval state machine.
type ComputerTargetAdapter struct {
	computers ComputerReader
	teams     TeamDirectory
	grants    GrantWriter
}

// NewComputerTargetAdapter creates the computer target adapter.
func NewComputerTargetAdapter(computers ComputerReader, teams TeamDirectory, grants GrantWriter) *ComputerTargetAdapter {
	return &ComputerTargetAdapter{computers: computers, teams: teams, grants: grants}
}

func (a *ComputerTargetAdapter) Type() string { return TargetTypeComputer }

func (a *ComputerTargetAdapter) Get(ctx context.Context, id string) (Target, error) {
	computer, err := a.computers.Get(ctx, id)
	if err != nil || computer == nil {
		return nil, fmt.Errorf("%w: %v", ErrComputerNotFound, err)
	}
	return &computerTarget{computer: computer}, nil
}

func (a *ComputerTargetAdapter) Name(ctx context.Context, target Target) (string, error) {
	item, ok := target.(*computerTarget)
	if !ok || item.computer == nil {
		return "", ErrComputerNotFound
	}
	return item.computer.Name, nil
}

func (a *ComputerTargetAdapter) AuthorizeCreate(ctx context.Context, actor Actor, target Target) error {
	item, ok := target.(*computerTarget)
	if !ok || item.computer == nil {
		return ErrComputerNotFound
	}
	if strings.TrimSpace(item.computer.TeamID) == "" {
		return ErrTeamRequired
	}
	if item.computer.UserID != actor.UserID {
		return ErrForbidden
	}
	return nil
}

func (a *ComputerTargetAdapter) AutoApprove(ctx context.Context, actor Actor, target Target) (bool, error) {
	return false, nil
}

func (a *ComputerTargetAdapter) ValidateSharePayload(ctx context.Context, actor Actor, target Target, raw map[string]any) (map[string]any, error) {
	item, ok := target.(*computerTarget)
	if !ok || item.computer == nil {
		return nil, ErrComputerNotFound
	}
	return validateComputerSharePayload(ctx, a.teams, item.computer.TeamID, actor.UserID, raw)
}

func (a *ComputerTargetAdapter) FinalizeShare(ctx context.Context, task *ApprovalRequest, target Target, grants GrantWriter) (*FinalizeResult, error) {
	item, ok := target.(*computerTarget)
	if !ok || item.computer == nil {
		return nil, ErrComputerNotFound
	}
	changes := []grant.Change{}
	targets, err := computerGrantTargets(task.Payload, item.computer)
	if err != nil {
		return nil, err
	}
	for _, target := range targets {
		change, err := grants.EnsureActive(ctx, grant.GrantInput{
			ResourceType:      grant.ResourceComputer,
			ResourceID:        item.computer.ID,
			SubjectType:       target.SubjectType,
			SubjectID:         target.SubjectID,
			Permissions:       []string{grant.PermissionUse},
			ApprovalRequestID: task.ID,
			GrantedBy:         task.RequestedBy,
			Metadata:          map[string]any{"approval_id": task.ID},
		})
		if err != nil {
			if rbErr := rollbackGrants(ctx, grants, changes); rbErr != nil {
				return nil, fmt.Errorf("%w: %v (original: %v)", ErrRollbackFailed, rbErr, err)
			}
			return nil, err
		}
		changes = append(changes, change)
	}
	visibility, err := computerShareVisibility(task.Payload)
	if err != nil {
		if rbErr := rollbackGrants(ctx, grants, changes); rbErr != nil {
			return nil, fmt.Errorf("%w: %v (original: %v)", ErrRollbackFailed, rbErr, err)
		}
		return nil, err
	}
	previous := item.computer.Visibility
	state := map[string]any{"previous_visibility": previous, "visibility_changed": false}
	if visibility != "" && visibility != previous {
		if _, err := a.computers.SetVisibility(ctx, item.computer.ID, visibility); err != nil {
			if rbErr := rollbackGrants(ctx, grants, changes); rbErr != nil {
				return nil, fmt.Errorf("%w: %v (original: %v)", ErrRollbackFailed, rbErr, err)
			}
			return nil, err
		}
		state["visibility_changed"] = true
	}
	return &FinalizeResult{Changes: changes, State: state}, nil
}

func (a *ComputerTargetAdapter) RollbackShare(ctx context.Context, task *ApprovalRequest, target Target, result *FinalizeResult) error {
	if result == nil {
		return nil
	}
	for i := len(result.Changes) - 1; i >= 0; i-- {
		if err := a.grants.Rollback(ctx, result.Changes[i]); err != nil {
			return fmt.Errorf("%w: %v", ErrRollbackFailed, err)
		}
	}
	if changed, _ := result.State["visibility_changed"].(bool); changed {
		previous, _ := result.State["previous_visibility"].(string)
		item, ok := target.(*computerTarget)
		if !ok || item.computer == nil {
			return ErrComputerNotFound
		}
		if _, err := a.computers.SetVisibility(ctx, item.computer.ID, previous); err != nil {
			return err
		}
	}
	return nil
}

func rollbackGrants(ctx context.Context, grants GrantWriter, changes []grant.Change) error {
	for i := len(changes) - 1; i >= 0; i-- {
		if err := grants.Rollback(ctx, changes[i]); err != nil {
			return err
		}
	}
	return nil
}

func validateComputerSharePayload(ctx context.Context, teams TeamDirectory, teamID, requester string, raw map[string]any) (map[string]any, error) {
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

func computerShareVisibility(payload map[string]any) (string, error) {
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

func computerGrantTargets(payload map[string]any, computer *computertypes.Computer) ([]grantTarget, error) {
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
