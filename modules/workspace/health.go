package workspace

import (
	"context"
	"fmt"
	"strings"
	"time"

	taiws "github.com/yaoapp/tai-golang/types"
	"github.com/yaoapp/yao/modules/workspace/types"
)

// HealthReport summarizes one Workspace metadata/runtime reconciliation pass.
type HealthReport struct {
	ComputerID    string   `json:"computer_id,omitempty"`
	Checked       int      `json:"checked"`
	Active        int      `json:"active"`
	Suspended     int      `json:"suspended"`
	Attached      int      `json:"attached"`
	RemoteMissing []string `json:"remote_missing,omitempty"`
	Unknown       []string `json:"unknown,omitempty"`
	Errors        []string `json:"errors,omitempty"`
}

// IsAdmin reports whether the caller may run an administrative health check.
func (s *Service) IsAdmin(ctx context.Context, p Principal) bool {
	if p.System {
		return true
	}
	return s.access != nil && s.access.IsAdmin(ctx, p)
}

// HealthCheckAll checks every Computer that has Workspace metadata.
func (s *Service) HealthCheckAll(ctx context.Context) (HealthReport, error) {
	if err := ctx.Err(); err != nil {
		return HealthReport{}, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		return HealthReport{}, err
	}
	items, err := store.List(ctx, types.Filter{})
	if err != nil {
		return HealthReport{}, err
	}
	byComputer := map[string]bool{}
	for _, item := range items {
		if item.ComputerID != "" {
			byComputer[item.ComputerID] = true
		}
	}
	out := HealthReport{}
	for computerID := range byComputer {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		report, err := s.HealthCheck(ctx, computerID)
		out.Checked += report.Checked
		out.Active += report.Active
		out.Suspended += report.Suspended
		out.Attached += report.Attached
		out.RemoteMissing = append(out.RemoteMissing, report.RemoteMissing...)
		out.Unknown = append(out.Unknown, report.Unknown...)
		out.Errors = append(out.Errors, report.Errors...)
		if err != nil {
			out.Errors = append(out.Errors, err.Error())
		}
	}
	return out, nil
}

// HealthCheck reconciles one Computer's Workspace metadata with Tai.
func (s *Service) HealthCheck(ctx context.Context, computerID string) (HealthReport, error) {
	report := HealthReport{ComputerID: computerID}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	computer, err := s.computer(ctx, computerID)
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report, err
	}
	if s.runtime == nil {
		err := fmt.Errorf("%w: runtime is not configured", ErrRuntimeUnavailable)
		report.Errors = append(report.Errors, err.Error())
		return report, err
	}
	entries, err := s.runtime.List(ctx, computer.NodeID, taiws.ListOptions{})
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report, err
	}
	store, err := s.storeOrErr()
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report, err
	}
	items, err := store.List(ctx, types.Filter{ComputerID: computerID})
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report, err
	}
	byID := make(map[string]taiws.RegistryEntry, len(entries))
	byOwnerName := make(map[string][]taiws.RegistryEntry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
		key := ownerNameKey(entry.Owner, entry.Name)
		byOwnerName[key] = append(byOwnerName[key], entry)
	}
	for _, item := range items {
		report.Checked++
		if item.RemoteID != "" {
			if _, ok := byID[item.RemoteID]; ok {
				report.Active++
				continue
			}
			report.RemoteMissing = append(report.RemoteMissing, item.ID)
			if item.Status != types.StatusArchived {
				if err := store.Update(ctx, item.ID, map[string]interface{}{"status": types.StatusSuspended}); err != nil {
					report.Errors = append(report.Errors, err.Error())
				} else {
					report.Suspended++
				}
			}
			continue
		}
		state, _ := item.Metadata["_provisioning_state"].(string)
		if state != "unknown" && state != "failed" && state != "" {
			report.Unknown = append(report.Unknown, item.ID)
			continue
		}
		key := ownerNameKey(ownerKey(item.Scope, item.UserID, item.TeamID), item.Name)
		matches := byOwnerName[key]
		if len(matches) != 1 {
			report.Unknown = append(report.Unknown, item.ID)
			continue
		}
		entry := matches[0]
		metadata := internalMetadata(item.Metadata, map[string]any{"_provisioning_state": "created"})
		fields := map[string]interface{}{"remote_id": entry.ID, "status": types.StatusActive, "metadata": metadata}
		if err := store.Update(ctx, item.ID, fields); err != nil {
			report.Errors = append(report.Errors, err.Error())
			continue
		}
		report.Attached++
		report.Active++
	}
	return report, nil
}

// RunHealthWorker periodically reconciles Workspace metadata with Tai until ctx
// is canceled. It is safe to run alongside normal HTTP traffic: it only repairs
// metadata, never creates or claims runtime workspaces.
func (s *Service) RunHealthWorker(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			_, _ = s.HealthCheckAll(checkCtx)
			cancel()
		}
	}
}

func ownerNameKey(owner, name string) string {
	return strings.TrimSpace(owner) + "\x00" + strings.TrimSpace(name)
}
