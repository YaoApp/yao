package approval

import (
	"context"
	"fmt"
	"strings"
)

type resolvedStep struct {
	Approvers []string
	Auto      bool
}

func resolveStepApprovers(ctx context.Context, teams TeamDirectory, teamID string, step FlowStep, requester string) (resolvedStep, error) {
	if teams == nil {
		return resolvedStep{}, fmt.Errorf("%w: team directory is not configured", ErrNoApprovers)
	}
	switch step.ApproverType {
	case ApproverTeamOwner:
		if strings.TrimSpace(teamID) == "" {
			return resolvedStep{}, ErrTeamRequired
		}
		ownerID, err := teams.TeamOwnerID(ctx, teamID)
		if err != nil || strings.TrimSpace(ownerID) == "" {
			return resolvedStep{}, ErrNoApprovers
		}
		return resolvedStep{Approvers: []string{ownerID}, Auto: ownerID == requester}, nil
	case ApproverUser, ApproverRole:
		return resolvedStep{}, ErrApproverUnsupported
	default:
		return resolvedStep{}, ErrApproverUnsupported
	}
}

func validateStepCapacity(step FlowStep, approvers []string) error {
	if step.Mode == ModeAll && step.RequiredCount > len(approvers) {
		return fmt.Errorf("%w: required_count exceeds approver count", ErrNoApprovers)
	}
	return nil
}
