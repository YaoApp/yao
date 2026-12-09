package computer

import (
	"errors"
	"fmt"
	"strings"
)

const (
	ProviderErrorInsufficientCredit = "provider_insufficient_credit"
	ProviderErrorUnauthorized       = "provider_unauthorized"
	ProviderErrorNotFound           = "provider_not_found"
	ProviderErrorRateLimited        = "provider_rate_limited"
	ProviderErrorUnavailable        = "provider_unavailable"
	ProviderErrorStartFailed        = "provider_start_failed"
	ProviderErrorReleaseFailed      = "provider_release_failed"
)

// ProviderError preserves the upstream Tao error envelope while adding the
// operation and resource identifiers needed by the HTTP layer.
type ProviderError struct {
	Operation  string
	Status     int
	Code       string
	Message    string
	InstanceID string
	TaskID     string
	Err        error
}

func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("cloud provider %s failed: status=%d code=%s: %s", e.Operation, e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("cloud provider %s failed: status=%d: %s", e.Operation, e.Status, e.Message)
}

func (e *ProviderError) Unwrap() error { return e.Err }

// StableCode maps upstream status/code to the API contract. Release errors
// always use provider_release_failed so CUI can distinguish a failed cleanup
// from a failed reconnect.
func (e *ProviderError) StableCode() string {
	if e == nil {
		return ProviderErrorStartFailed
	}
	if strings.EqualFold(e.Operation, "release") {
		return ProviderErrorReleaseFailed
	}
	switch strings.ToLower(strings.TrimSpace(e.Code)) {
	case "insufficient_credit", "insufficient_balance":
		return ProviderErrorInsufficientCredit
	case "unauthorized", "invalid_api_key", "forbidden", "invalid_token":
		return ProviderErrorUnauthorized
	case "not_found":
		return ProviderErrorNotFound
	case "rate_limit_exceeded", "rate_limited":
		return ProviderErrorRateLimited
	}
	switch {
	case e.Status == 402:
		return ProviderErrorInsufficientCredit
	case e.Status == 401 || e.Status == 403:
		return ProviderErrorUnauthorized
	case e.Status == 404:
		return ProviderErrorNotFound
	case e.Status == 429:
		return ProviderErrorRateLimited
	case e.Status >= 500:
		return ProviderErrorUnavailable
	default:
		return ProviderErrorStartFailed
	}
}

// ProviderErrorFrom converts an APIError to a ProviderError. It returns nil
// when err is not an upstream HTTP error, allowing callers to retain their
// existing non-provider fallback.
func ProviderErrorFrom(operation, instanceID, taskID string, err error) *ProviderError {
	if err == nil {
		return nil
	}
	var current *ProviderError
	if errors.As(err, &current) {
		return current
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return nil
	}
	return &ProviderError{
		Operation: operation, Status: apiErr.Status, Code: apiErr.Code,
		Message: apiErr.Message, InstanceID: instanceID, TaskID: taskID, Err: err,
	}
}

func wrapProviderError(operation, instanceID, taskID string, err error) error {
	if providerErr := ProviderErrorFrom(operation, instanceID, taskID, err); providerErr != nil {
		return fmt.Errorf("%w: %w", ErrCloudStartFailed, providerErr)
	}
	return fmt.Errorf("%w: %v", ErrCloudStartFailed, err)
}
