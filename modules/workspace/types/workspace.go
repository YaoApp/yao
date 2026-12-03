// Package types contains the public Workspace module data contracts.
package types

import "time"

const (
	ScopeUser = "user"
	ScopeTeam = "team"

	VisibilityPrivate = "private"
	VisibilityShared  = "shared"

	StatusProvisioning = "provisioning"
	StatusActive       = "active"
	StatusSuspended    = "suspended"
	StatusArchived     = "archived"
)

// Workspace is one Yao workspace metadata row.
type Workspace struct {
	ID          string                        `json:"id"`
	Name        string                        `json:"name"`
	Description string                        `json:"description,omitempty"`
	Scope       string                        `json:"scope"`
	Visibility  string                        `json:"visibility"`
	ComputerID  string                        `json:"computer_id"`
	RemoteID    string                        `json:"-"`
	Status      string                        `json:"status"`
	Position    int                           `json:"position"`
	Pinned      bool                          `json:"pinned"`
	Listed      bool                          `json:"listed"`
	Metadata    map[string]any                `json:"metadata,omitempty"`
	I18n        map[string]LocalizedWorkspace `json:"__i18n,omitempty"`
	UserID      string                        `json:"-"`
	TeamID      string                        `json:"-"`
	CreatedAt   time.Time                     `json:"created_at,omitempty"`
	UpdatedAt   time.Time                     `json:"updated_at,omitempty"`
}

// Filter filters Workspace listings.
type Filter struct {
	ComputerID string
	Scope      string
	Status     string
	Listed     *bool
	UserID     string
	TeamID     string
	IDs        []string
	Page       int
	PageSize   int
}

// CreateRequest is the internal Create payload.
type CreateRequest struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Scope       string         `json:"scope"`
	Visibility  string         `json:"visibility"`
	ComputerID  string         `json:"computer_id"`
	Metadata    map[string]any `json:"metadata"`
	UserID      string         `json:"-"`
	TeamID      string         `json:"-"`
}

// UpdateRequest contains mutable Workspace fields.
type UpdateRequest struct {
	Name        *string        `json:"name"`
	Description *string        `json:"description"`
	Visibility  *string        `json:"visibility"`
	Position    *int           `json:"position"`
	Pinned      *bool          `json:"pinned"`
	Listed      *bool          `json:"listed"`
	Metadata    map[string]any `json:"metadata"`
}

// Page is a workspace list page.
type Page struct {
	Data     []Workspace `json:"data"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
	Total    int         `json:"total"`
}

// DeleteResult reports a Computer cascade cleanup.
type DeleteResult struct {
	Deleted       int `json:"deleted"`
	RuntimeFailed int `json:"runtime_failed"`
	GrantsRevoked int `json:"grants_revoked"`
}

// CascadeOptions controls Computer cascade cleanup.
type CascadeOptions struct {
	SkipRuntime bool
}

// Public returns a copy safe for HTTP responses; internal metadata keys are
// removed and the remote ID stays hidden.
func (w Workspace) Public() Workspace {
	if w.Metadata != nil {
		metadata := make(map[string]any, len(w.Metadata))
		for key, value := range w.Metadata {
			if len(key) > 0 && key[0] == '_' {
				continue
			}
			metadata[key] = value
		}
		w.Metadata = metadata
	}
	w.RemoteID = ""
	return w
}

// Public returns a page with internal metadata removed.
func (p Page) Public() Page {
	out := p
	out.Data = make([]Workspace, 0, len(p.Data))
	for _, item := range p.Data {
		out.Data = append(out.Data, item.Public())
	}
	return out
}

// LocalizedWorkspace is one locale entry in Workspace __i18n.
type LocalizedWorkspace struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}
