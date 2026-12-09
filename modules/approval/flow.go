package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// DefaultFlowSlug is the first-phase computer share flow.
const DefaultFlowSlug = "computer.share"

// DefaultWorkspaceFlowSlug is the workspace share flow.
const DefaultWorkspaceFlowSlug = "workspace.share"

// DefaultFlowExpiresIn is 24 hours in seconds.
const DefaultFlowExpiresIn = 86400

// EnsureDefaultFlows creates the computer.share v1 flow when absent.
func EnsureDefaultFlows(ctx context.Context, store FlowStore) error {
	if store == nil {
		return fmt.Errorf("%w: flow store is nil", ErrFlowInvalid)
	}
	flows := []*Flow{
		defaultFlow(DefaultFlowSlug, "Computer share", TargetTypeComputer),
		defaultFlow(DefaultWorkspaceFlowSlug, "Workspace share", TargetTypeWorkspace),
	}
	for _, flow := range flows {
		_, err := store.ResolveActive(ctx, FlowKey{TargetType: flow.TargetType, RequestType: flow.RequestType, Action: flow.Action}, "")
		if err == nil {
			continue
		}
		if err != ErrFlowNotFound {
			return err
		}
		expires := DefaultFlowExpiresIn
		flow.ExpiresIn = &expires
		flow.ID = NewFlowID()
		if err := ValidateFlow(flow); err != nil {
			return err
		}
		if err := store.Activate(ctx, flow); err != nil {
			return err
		}
	}
	return nil
}

func defaultFlow(slug, name, targetType string) *Flow {
	return &Flow{
		Slug: slug, Name: name, Version: 1, Status: FlowStatusActive,
		TargetType: targetType, RequestType: RequestTypeShare, Action: ActionGrant,
		Scope: ScopeSystem,
		Steps: []FlowStep{{
			StepNo: 1, Name: "Team owner approval", ApproverType: ApproverTeamOwner,
			Mode: ModeAny, RequiredCount: 1,
		}},
	}
}

// ValidateFlow validates a flow and its steps.
func ValidateFlow(flow *Flow) error {
	if flow == nil {
		return fmt.Errorf("%w: nil flow", ErrFlowInvalid)
	}
	flow.Slug = strings.TrimSpace(flow.Slug)
	flow.TeamID = strings.TrimSpace(flow.TeamID)
	if flow.Slug == "" || flow.Version < 1 {
		return fmt.Errorf("%w: slug and version are required", ErrFlowInvalid)
	}
	if flow.Name == "" {
		return fmt.Errorf("%w: name is required", ErrFlowInvalid)
	}
	switch flow.Scope {
	case ScopeSystem:
		if flow.TeamID != "" {
			return fmt.Errorf("%w: system flow must not have team_id", ErrFlowInvalid)
		}
	case ScopeTeam:
		if flow.TeamID == "" {
			return fmt.Errorf("%w: team flow requires team_id", ErrFlowInvalid)
		}
	case ScopeUser:
		return fmt.Errorf("%w: user scope is reserved", ErrFlowInvalid)
	default:
		return fmt.Errorf("%w: invalid scope", ErrFlowInvalid)
	}
	if strings.TrimSpace(flow.TargetType) == "" || flow.RequestType != RequestTypeShare || flow.Action != ActionGrant {
		return fmt.Errorf("%w: unsupported business key", ErrFlowInvalid)
	}
	if flow.ExpiresIn != nil && *flow.ExpiresIn < 0 {
		return fmt.Errorf("%w: negative expires_in", ErrFlowInvalid)
	}
	if len(flow.Steps) == 0 {
		return fmt.Errorf("%w: steps are required", ErrFlowInvalid)
	}
	for index, step := range flow.Steps {
		if step.StepNo != index+1 {
			return fmt.Errorf("%w: step numbers must start at 1 and be contiguous", ErrFlowInvalid)
		}
		if strings.TrimSpace(step.Name) == "" {
			return fmt.Errorf("%w: step name is required", ErrFlowInvalid)
		}
		switch step.ApproverType {
		case ApproverTeamOwner:
			if step.ApproverID != "" {
				return fmt.Errorf("%w: team_owner must not set approver_id", ErrFlowInvalid)
			}
		case ApproverUser:
			if step.ApproverID == "" {
				return fmt.Errorf("%w: user approver requires approver_id", ErrFlowInvalid)
			}
		case ApproverRole:
			if step.ApproverID == "" {
				return fmt.Errorf("%w: role approver requires approver_id", ErrFlowInvalid)
			}
		default:
			return fmt.Errorf("%w: unknown approver_type", ErrFlowInvalid)
		}
		if step.Mode != ModeAny && step.Mode != ModeAll {
			return fmt.Errorf("%w: unknown step mode", ErrFlowInvalid)
		}
		if step.RequiredCount < 1 {
			return fmt.Errorf("%w: required_count must be >= 1", ErrFlowInvalid)
		}
	}
	return nil
}

// NormalizeFlow applies defaults to optional fields.
func NormalizeFlow(flow *Flow) {
	if flow == nil {
		return
	}
	flow.Slug = strings.TrimSpace(flow.Slug)
	flow.TeamID = strings.TrimSpace(flow.TeamID)
	if flow.Version == 0 {
		flow.Version = 1
	}
	if flow.Status == "" {
		flow.Status = FlowStatusDraft
	}
	if flow.Scope == "" {
		flow.Scope = ScopeSystem
	}
	for index := range flow.Steps {
		if flow.Steps[index].Mode == "" {
			flow.Steps[index].Mode = ModeAny
		}
		if flow.Steps[index].RequiredCount == 0 {
			flow.Steps[index].RequiredCount = 1
		}
	}
}

// SnapshotFlow returns the immutable subset stored on an approval request.
func SnapshotFlow(flow *Flow) *Flow {
	if flow == nil {
		return nil
	}
	copied := *flow
	copied.Status = ""
	copied.TeamID = ""
	copied.Metadata = cloneMap(flow.Metadata)
	copied.Steps = make([]FlowStep, len(flow.Steps))
	copy(copied.Steps, flow.Steps)
	if flow.ExpiresIn != nil {
		value := *flow.ExpiresIn
		copied.ExpiresIn = &value
	}
	return &copied
}

func flowActiveKey(slug, scope, teamID string) string {
	raw, _ := json.Marshal([]string{strings.TrimSpace(slug), strings.TrimSpace(scope), strings.TrimSpace(teamID)})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func cloneMap(value map[string]any) map[string]any {
	out := map[string]any{}
	for key, item := range value {
		out[key] = item
	}
	return out
}
