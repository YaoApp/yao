package approval

import (
	"context"
	"time"

	"github.com/yaoapp/yao/modules/grant"
)

// RepairFinalization clears stale finalization claims so a request can be
// retried or cancelled. It deliberately does not auto-retry side effects.
func (s *Service) RepairFinalization(ctx context.Context, staleBefore time.Time, limit int) (int, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	if limit <= 0 {
		limit = 100
	}
	rows, _, err := s.requests.List(ctx, RequestFilter{Status: StatusPending})
	if err != nil {
		return 0, err
	}
	count := 0
	for _, task := range rows {
		if task.FinalizingAt == nil || !task.FinalizingAt.Before(staleBefore) {
			continue
		}
		affected, err := s.requests.UpdateWhere(ctx, RequestWhere{
			ID: task.ID, Status: StatusPending, Revision: intPtr(task.Revision), FinalizingAtNotNull: true,
		}, map[string]interface{}{"finalizing_at": nil, "revision": task.Revision + 1})
		if err != nil {
			return count, err
		}
		if affected > 0 {
			count++
		}
		if count >= limit {
			break
		}
	}
	return count, nil
}

// FinalizationIssue describes an approved request whose projection is missing.
type FinalizationIssue struct {
	ApprovalID string
	Reason     string
}

// AuditApprovedFinalizations checks approved requests for the final approve
// history and target grants. It reports issues; callers decide whether to
// repair manually.
func (s *Service) AuditApprovedFinalizations(ctx context.Context, limit int) ([]FinalizationIssue, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	rows, _, err := s.requests.List(ctx, RequestFilter{Status: StatusApproved})
	if err != nil {
		return nil, err
	}
	issues := []FinalizationIssue{}
	reader, _ := s.grants.(interface {
		Authorize(context.Context, grant.AccessRequest) (grant.Decision, error)
	})
	for _, task := range rows {
		if len(issues) >= limit {
			break
		}
		if task.TargetType != TargetTypeComputer {
			// Workspace and future target adapters own their reconciliation;
			// computer is the only target with legacy repair support.
			continue
		}
		if !hasFinalApprove(task.History) {
			issues = append(issues, FinalizationIssue{ApprovalID: task.ID, Reason: "missing final approve history"})
			continue
		}
		if reader == nil {
			continue
		}
		computer, err := s.computers.Get(ctx, task.TargetID)
		if err != nil || computer == nil {
			issues = append(issues, FinalizationIssue{ApprovalID: task.ID, Reason: "target computer missing"})
			continue
		}
		targets, err := grantTargets(task.Payload, computer)
		if err != nil {
			issues = append(issues, FinalizationIssue{ApprovalID: task.ID, Reason: err.Error()})
			continue
		}
		for _, target := range targets {
			decision, err := reader.Authorize(ctx, grant.AccessRequest{
				Subject:     grant.Subject{UserID: subjectUserID(target), TeamID: subjectTeamID(target)},
				Resource:    grant.Resource{Type: grant.ResourceComputer, ID: computer.ID},
				Permissions: []string{grant.PermissionUse},
			})
			if err != nil || !decision.Allowed {
				issues = append(issues, FinalizationIssue{ApprovalID: task.ID, Reason: "missing target grant"})
				break
			}
		}
	}
	return issues, nil
}

func hasFinalApprove(history []HistoryEntry) bool {
	if len(history) == 0 {
		return false
	}
	return history[len(history)-1].Decision == DecisionApprove
}

func subjectUserID(target grantTarget) string {
	if target.SubjectType == grant.SubjectUser {
		return target.SubjectID
	}
	return ""
}

func subjectTeamID(target grantTarget) string {
	if target.SubjectType == grant.SubjectTeam {
		return target.SubjectID
	}
	return ""
}
