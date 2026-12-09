// Package session implements Yao-owned session metadata, turn history and the
// adapter to the Tai session runtime.
package session

import (
	"context"
	"errors"
	"time"

	"github.com/yaoapp/gou/model"
	taiwstypes "github.com/yaoapp/tai-golang/types"
)

const (
	StatusPending   = "pending"
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusWaiting   = "waiting"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
	StatusArchived  = "archived"
)

const (
	TurnStatusPending   = "pending"
	TurnStatusRunning   = "running"
	TurnStatusCompleted = "completed"
	TurnStatusFailed    = "failed"
	TurnStatusCancelled = "cancelled"
)

const (
	RealtimeStarting = "starting"
	RealtimeActive   = "active"
	RealtimeStopped  = "stopped"
	RealtimeError    = "error"
)

var (
	ErrNotFound           = errors.New("session not found")
	ErrForbidden          = errors.New("session forbidden")
	ErrConflict           = errors.New("session conflict")
	ErrInvalid            = errors.New("invalid session request")
	ErrRuntimeUnavailable = errors.New("session runtime unavailable")
)

// Principal is the authenticated caller for a session operation.
type Principal struct {
	UserID  string
	TeamID  string
	IsAdmin bool
}

// Session is the persisted Yao session record.
type Session struct {
	ID                  string         `json:"id"`
	SessionID           string         `json:"session_id"`
	Title               string         `json:"title"`
	Prompt              string         `json:"prompt,omitempty"`
	Summary             string         `json:"summary,omitempty"`
	Tags                []string       `json:"tags,omitempty"`
	ComputerID          string         `json:"computer_id,omitempty"`
	NodeID              string         `json:"node_id,omitempty"`
	WorkspaceID         string         `json:"workspace_id,omitempty"`
	RemoteWorkspaceID   string         `json:"-"`
	Model               string         `json:"model,omitempty"`
	Effort              string         `json:"effort,omitempty"`
	Lifetime            string         `json:"lifetime,omitempty"`
	Approval            string         `json:"approval,omitempty"`
	Agent               string         `json:"agent,omitempty"`
	Status              string         `json:"status"`
	RequestParams       map[string]any `json:"request_params,omitempty"`
	VaultGrants         map[string]any `json:"vault_grants,omitempty"`
	ParentSessionID     string         `json:"parent_session_id,omitempty"`
	RootSessionID       string         `json:"root_session_id,omitempty"`
	ForkedFromTurnID    string         `json:"forked_from_turn_id,omitempty"`
	ForkedFromMessageID string         `json:"forked_from_message_id,omitempty"`
	BoardID             string         `json:"board_id,omitempty"`
	BoardColumnID       string         `json:"board_column_id,omitempty"`
	Queue               []any          `json:"queue,omitempty"`
	Steering            map[string]any `json:"steering,omitempty"`
	Usage               map[string]any `json:"usage,omitempty"`
	LastMessageAt       *time.Time     `json:"last_message_at,omitempty"`
	Metadata            map[string]any `json:"metadata,omitempty"`
	UserID              string         `json:"-"`
	TeamID              string         `json:"-"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
}

// Turn is a single user input to assistant result cycle. It is persisted only
// when the turn reaches a terminal state.
type Turn struct {
	ID            string         `json:"-"`
	TurnID        string         `json:"turn_id"`
	SessionID     string         `json:"session_id"`
	TurnIndex     int            `json:"turn_index"`
	Status        string         `json:"status"`
	Input         map[string]any `json:"input,omitempty"`
	Output        map[string]any `json:"output,omitempty"`
	Usage         map[string]any `json:"usage,omitempty"`
	Error         string         `json:"error,omitempty"`
	ComputerID    string         `json:"computer_id,omitempty"`
	NodeID        string         `json:"node_id,omitempty"`
	RequestParams map[string]any `json:"request_params,omitempty"`
	StartedAt     *time.Time     `json:"started_at,omitempty"`
	EndedAt       *time.Time     `json:"ended_at,omitempty"`
	Events        []Event        `json:"events,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
	UserID        string         `json:"-"`
	TeamID        string         `json:"-"`
}

// Event is one normalized ACP event stored in a turn.
type Event struct {
	Seq  uint64         `json:"seq,omitempty"`
	Kind string         `json:"kind"`
	Data map[string]any `json:"data,omitempty"`
}

// SessionFilter filters session lists.
type SessionFilter struct {
	ComputerID string
	Status     string
	Page       int
	PageSize   int
}

// TurnFilter filters turn history.
type TurnFilter struct {
	Before         string
	Limit          int
	Page           int
	PageSize       int
	IncludeRunning bool
}

// CreateRequest is the public session create payload.
type CreateRequest struct {
	Title       string         `json:"title"`
	ComputerID  string         `json:"computer_id"`
	WorkspaceID string         `json:"workspace_id"`
	Model       string         `json:"model"`
	Effort      string         `json:"effort"`
	Lifetime    string         `json:"lifetime"`
	Approval    string         `json:"approval"`
	Agent       string         `json:"agent"`
	VaultGrants map[string]any `json:"vault_grants,omitempty"`
	BoardID     string         `json:"board_id,omitempty"`
	ColumnID    string         `json:"column_id,omitempty"`
}

// UpdateRequest updates Yao-owned session metadata.
type UpdateRequest struct {
	Title         *string        `json:"title,omitempty"`
	Model         *string        `json:"model,omitempty"`
	Effort        *string        `json:"effort,omitempty"`
	Lifetime      *string        `json:"lifetime,omitempty"`
	Approval      *string        `json:"approval,omitempty"`
	Agent         *string        `json:"agent,omitempty"`
	BoardID       *string        `json:"board_id,omitempty"`
	ColumnID      *string        `json:"column_id,omitempty"`
	RequestParams map[string]any `json:"request_params,omitempty"`
	VaultGrants   map[string]any `json:"vault_grants,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// Store persists sessions and terminal turns.
type Store interface {
	CreateSession(ctx context.Context, item *Session) error
	UpdateSession(ctx context.Context, sessionID string, fields map[string]any) error
	GetSession(ctx context.Context, sessionID string) (*Session, error)
	ListSessions(ctx context.Context, p Principal, filter SessionFilter) ([]*Session, int, error)
	DeleteSession(ctx context.Context, sessionID string) error
	CreateTurn(ctx context.Context, turn *Turn) error
	ListTurns(ctx context.Context, sessionID string, filter TurnFilter) ([]*Turn, int, error)
	GetTurn(ctx context.Context, sessionID, turnID string) (*Turn, error)
	CreateRealtime(ctx context.Context, item *RealtimeSession) error
	UpdateRealtime(ctx context.Context, realtimeID string, fields map[string]any) error
	CreateRealtimeSnapshot(ctx context.Context, item *RealtimeSnapshot) error
	UpsertRealtimeTask(ctx context.Context, item *RealtimeTask) error
	ListRealtimeTasks(ctx context.Context, sessionID string) ([]*RealtimeTask, error)
}

// Runtime is the narrow Tai session runtime used by Yao.
type Runtime interface {
	OpenSession(ctx context.Context, nodeID, sessionID string, req *taiwstypes.SessionRequest, p Principal) (LiveSession, error)
	ResumeSession(ctx context.Context, nodeID, sessionID string, lastCtrlSeq, lastDataSeq uint64, p Principal) (LiveSession, error)
	CloseSession(ctx context.Context, nodeID, sessionID string) error
}

// LiveSession is the subset of Tai Session needed by the service and API.
type LiveSession interface {
	ID() string
	Status() taiwstypes.SessionStatus
	Prompt(msg *taiwstypes.UserMessage) error
	Followup(msg *taiwstypes.UserMessage) (taiwstypes.Disposition, error)
	Steer(msg *taiwstypes.UserMessage) (taiwstypes.Disposition, error)
	Cancel() error
	Close(ctx context.Context) error
}

// Options configures a session service.
type Options struct {
	Store   Store
	Runtime Runtime
	Now     func() time.Time
	IDs     func() string
	Model   *model.Model

	// ResolveNode maps a Computer to its current Tai node.
	ResolveNode func(ctx context.Context, p Principal, computerID string) (string, error)
	// ValidateWorkspace checks that the caller can use the Workspace.
	ValidateWorkspace func(ctx context.Context, p Principal, workspaceID string) error
	// EnsureBranch creates the Session Workspace branch when absent.
	EnsureBranch func(ctx context.Context, p Principal, workspaceID, branch string) error
	// ResolveWorkspace maps a Yao Workspace ID to its Tai remote ID.
	ResolveWorkspace func(ctx context.Context, p Principal, workspaceID string) (string, error)
	// ResolveLLM builds the Tai providers matrix for a model/effort.
	ResolveLLM func(ctx context.Context, p Principal, model, effort string) ([]byte, error)
	// Events publishes Session lifecycle events.
	Events EventPublisher
}

// RealtimeSession is the persisted realtime lifecycle of a session.
type RealtimeSession struct {
	ID            string         `json:"id"`
	RealtimeID    string         `json:"session_realtime_id"`
	SessionID     string         `json:"session_id"`
	ComputerID    string         `json:"computer_id,omitempty"`
	NodeID        string         `json:"node_id,omitempty"`
	Status        string         `json:"status"`
	Capabilities  map[string]any `json:"capabilities,omitempty"`
	RequestParams map[string]any `json:"request_params,omitempty"`
	LastFlushAt   *time.Time     `json:"last_flush_at,omitempty"`
	LastFlushSeq  int64          `json:"last_flush_seq"`
	StartedAt     *time.Time     `json:"started_at,omitempty"`
	EndedAt       *time.Time     `json:"ended_at,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// RealtimeSnapshot is a persisted transcript/emotion segment of a Realtime session.
type RealtimeSnapshot struct {
	ID           string         `json:"id"`
	SnapshotID   string         `json:"session_realtime_snapshot_id"`
	RealtimeID   string         `json:"session_realtime_id"`
	SessionID    string         `json:"session_id"`
	SegmentIndex int            `json:"segment_index"`
	StartedAt    *time.Time     `json:"started_at,omitempty"`
	EndedAt      *time.Time     `json:"ended_at,omitempty"`
	Transcript   string         `json:"transcript,omitempty"`
	Emotion      map[string]any `json:"emotion,omitempty"`
	AudioRef     string         `json:"audio_ref,omitempty"`
	MotionRef    string         `json:"motion_ref,omitempty"`
	StorageType  string         `json:"storage_type,omitempty"`
	StorageRef   string         `json:"storage_ref,omitempty"`
	Status       string         `json:"status"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

// RealtimeTask is a persistent realtime task card.
type RealtimeTask struct {
	ID          string         `json:"-"`
	TaskID      string         `json:"task_id"`
	SessionID   string         `json:"session_id"`
	RealtimeID  string         `json:"session_realtime_id,omitempty"`
	Source      string         `json:"source,omitempty"`
	Instruction string         `json:"instruction,omitempty"`
	Status      string         `json:"status"`
	StartedAt   *time.Time     `json:"started_at,omitempty"`
	EndedAt     *time.Time     `json:"ended_at,omitempty"`
	Reason      string         `json:"reason,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}
