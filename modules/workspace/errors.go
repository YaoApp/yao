package workspace

import "errors"

var (
	// ErrNotFound is returned when a Workspace does not exist.
	ErrNotFound = errors.New("workspace not found")
	// ErrForbidden is returned when access is denied.
	ErrForbidden = errors.New("workspace forbidden")
	// ErrInvalid is returned for invalid input.
	ErrInvalid = errors.New("invalid workspace")
	// ErrConflict is returned for state conflicts.
	ErrConflict = errors.New("workspace conflict")
	// ErrNotReady is returned while runtime provisioning is in progress.
	ErrNotReady = errors.New("workspace not ready")
	// ErrRuntimeUnavailable is returned when the Tai node is unavailable.
	ErrRuntimeUnavailable = errors.New("workspace runtime unavailable")
	// ErrRuntimeMissing is returned when the remote workspace is gone.
	ErrRuntimeMissing = errors.New("workspace runtime missing")
	// ErrNotSupported is returned when the runtime lacks a capability.
	ErrNotSupported = errors.New("workspace not supported")
)
