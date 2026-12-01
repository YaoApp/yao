package computer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yaoapp/kun/log"
	computertypes "github.com/yaoapp/yao/modules/computer/types"
)

// Service orchestrates Tao purchase and Yao Computer lifecycle.
type Service struct {
	client      TaoComputersClient
	computers   ComputerService
	tai         TaiController
	controlKey  *ControlKey
	controlKeys map[string]*ControlKey
	products    ProductWriter
	serverURL   string
	locks       sync.Map // instance_id -> *sync.Mutex

	cloudTasks        CloudTaskStore
	taskKeys          KeyResolver
	workerMu          sync.Mutex
	workerStop        context.CancelFunc
	workerOnce        sync.Once
	processing        sync.Map // task_id -> struct{}
	taskCancels       sync.Map // task_id -> context.CancelFunc
	workerInterval    time.Duration
	reconnectWaitTime time.Duration
}

// NewService creates a Tao computer purchase service.
func NewService(client TaoComputersClient, computers ComputerService) *Service {
	return &Service{client: client, computers: computers}
}

// WithCloudWorkerInterval overrides the worker poll interval. It is primarily
// useful for deterministic tests; production uses two seconds.
func (s *Service) WithCloudWorkerInterval(interval time.Duration) *Service {
	s.workerInterval = interval
	return s
}

// WithTai sets the SSH/Tai controller used after Tao reports running.
func (s *Service) WithTai(tai TaiController) *Service {
	s.tai = tai
	return s
}

// WithControlKey sets the active Yao system-level Tai control key.
func (s *Service) WithControlKey(key *ControlKey) *Service {
	s.controlKey = key
	if key != nil {
		if s.controlKeys == nil {
			s.controlKeys = map[string]*ControlKey{}
		}
		if key.KeyID != "" {
			s.controlKeys[key.KeyID] = key
		}
	}
	return s
}

// WithControlKeys sets a control-key ring and its active key ID. Existing
// Computers keep using the key ID recorded in their metadata.
func (s *Service) WithControlKeys(activeID string, keys ...*ControlKey) *Service {
	s.controlKeys = map[string]*ControlKey{}
	for _, key := range keys {
		if key == nil {
			continue
		}
		if key.KeyID == "" {
			continue
		}
		s.controlKeys[key.KeyID] = key
	}
	if key := s.controlKeys[activeID]; key != nil {
		s.controlKey = key
	}
	return s
}

func (s *Service) activeControlKey() *ControlKey {
	if s.controlKey != nil {
		return s.controlKey
	}
	for _, key := range s.controlKeys {
		return key
	}
	return nil
}

func (s *Service) controlKeyFor(computer *computertypes.Computer) *ControlKey {
	if computer != nil && computer.Metadata != nil {
		if id, ok := computer.Metadata["tai_control_key_id"].(string); ok && id != "" {
			if key := s.controlKeys[id]; key != nil {
				return key
			}
		}
	}
	return s.activeControlKey()
}

// WithServerURL sets the Yao server URL passed to tai start.
func (s *Service) WithServerURL(serverURL string) *Service {
	s.serverURL = serverURL
	return s
}

// WithCloudReconnectWaitTimeout sets how long ReconnectCloud waits for the
// restarted Tai node to register. Zero uses the default.
func (s *Service) WithCloudReconnectWaitTimeout(timeout time.Duration) *Service {
	s.reconnectWaitTime = timeout
	return s
}

// Purchase creates a Tao host and immediately creates its Yao Computer.
func (s *Service) Purchase(ctx context.Context, taoKey string, req PurchaseRequest) (*PurchaseResult, error) {
	instance, err := s.createTaoInstance(ctx, taoKey, req)
	if err != nil {
		return nil, err
	}
	computer, err := s.attachComputer(ctx, instance, req)
	if err != nil {
		return nil, err
	}
	return &PurchaseResult{Instance: instance, Computer: computer}, nil
}

// createTaoInstance performs the Tao create half of a purchase. The caller can
// persist the returned instance before doing the Yao Computer half so a worker
// crash cannot silently create a second Tao host.
func (s *Service) createTaoInstance(ctx context.Context, taoKey string, req PurchaseRequest) (*Instance, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if strings.TrimSpace(req.Resource) == "" {
		return nil, fmt.Errorf("resource is required")
	}
	if s.client == nil {
		return nil, fmt.Errorf("tao computer service is not configured")
	}
	controlKey := s.activeControlKey()
	if controlKey == nil {
		return nil, ErrTaiControlKey
	}
	metadata := map[string]string{
		"computer_name":      computerName(req),
		"tai_control_key_id": controlKey.KeyID,
	}
	for key, value := range req.Metadata {
		metadata[key] = value
	}
	instance, err := s.client.Create(ctx, taoKey, CreateInstanceRequest{
		Resource: req.Resource, Region: req.Region, Name: req.Name,
		BillingUnit: req.BillingUnit, PeriodMonths: req.PeriodMonths,
		RequestParams: req.RequestParams, SSH: &SSHRequest{PublicKey: controlKey.PublicKey}, Metadata: metadata, IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		return nil, err
	}
	return instance, nil
}

// attachComputer creates/updates the Yao Computer for a Tao instance.
func (s *Service) attachComputer(ctx context.Context, instance *Instance, req PurchaseRequest) (*computertypes.Computer, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if s.computers == nil {
		return nil, fmt.Errorf("computer service is not configured")
	}
	controlKey := s.activeControlKey()
	if controlKey == nil {
		return nil, ErrTaiControlKey
	}
	image, _ := req.RequestParams["image"].(string)
	resource, region := instance.Resource, instance.Region
	if resource == "" {
		resource = req.Resource
	}
	if region == "" {
		region = req.Region
	}
	billingUnit := instance.BillingUnit
	if billingUnit == "" {
		billingUnit = req.BillingUnit
	}
	periodMonths := instance.PeriodMonths
	if periodMonths == 0 {
		periodMonths = req.PeriodMonths
	}
	snapshot := &computertypes.PurchaseSnapshot{
		Resource: resource, Region: region, Image: image,
		BillingUnit: billingUnit, PriceCredits: instance.PriceCredits,
		PriceTotalCredits: instance.PriceTotalCredits, ExpiresAt: instance.ExpiresAt,
		PurchasedAt: time.Now().UTC(),
	}
	if periodMonths > 0 {
		period := periodMonths
		snapshot.PeriodMonths = &period
	}
	metadata := map[string]interface{}{
		"resource":           req.Resource,
		"region":             req.Region,
		"sandbox_image":      req.Computer.SandboxImage,
		"image":              image,
		"tai_control_key_id": controlKey.KeyID,
	}
	if len(req.Members) > 0 {
		metadata["members"] = req.Members
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if existing := s.getComputerByInstance(ctx, instance.InstanceID); isDisconnected(existing) {
		return existing, nil
	}
	result, err := s.computers.CreateOrUpdate(ctx, computertypes.CreateOrUpdateComputerRequest{
		InstanceID:     instance.InstanceID,
		Name:           computerName(req),
		ProviderType:   "cloud",
		Scope:          scopeFor(req),
		Visibility:     req.Computer.Visibility,
		Status:         computertypes.StatusProvisioning,
		UserID:         req.UserID,
		TeamID:         req.TeamID,
		DataDir:        req.Computer.DataDir,
		LeaseSource:    req.Computer.LeaseSource,
		LeaseExpiresAt: req.Computer.LeaseExpiresAt,
		Metadata:       metadata,
		Snapshot:       nil,
		Purchase:       snapshot,
	})
	if err != nil {
		return nil, err
	}
	return result.Computer, nil
}

// getComputerByInstance keeps compatibility with test doubles that only
// implement the small ComputerService interface. The real computer service
// exposes GetByInstanceID.
func (s *Service) getComputerByInstance(ctx context.Context, instanceID string) *computertypes.Computer {
	if s.computers == nil || instanceID == "" {
		return nil
	}
	type instanceGetter interface {
		GetByInstanceID(context.Context, string) (*computertypes.Computer, error)
	}
	getter, ok := s.computers.(instanceGetter)
	if !ok {
		return nil
	}
	computer, err := getter.GetByInstanceID(ctx, instanceID)
	if err != nil {
		return nil
	}
	return computer
}

func isDisconnected(computer *computertypes.Computer) bool {
	return computer != nil && computer.Status == computertypes.StatusDisconnected
}

// View returns the upstream Tao instance without advancing Yao Computer state.
// It is the user-facing read-only path; provisioning belongs to the worker.
func (s *Service) View(ctx context.Context, taoKey, instanceID string) (*PurchaseResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.client == nil {
		return nil, fmt.Errorf("tao computer service is not configured")
	}
	instance, err := s.client.Get(ctx, taoKey, instanceID)
	if err != nil {
		return nil, err
	}
	return &PurchaseResult{Instance: instance}, nil
}

// Orchestrate advances an existing Tao instance's Computer lifecycle.
func (s *Service) Orchestrate(ctx context.Context, taoKey, instanceID string) (*PurchaseResult, error) {
	return s.Get(ctx, taoKey, instanceID)
}

// List returns Tao instances visible to the user key.
func (s *Service) List(ctx context.Context, taoKey string, opts ListOptions) ([]Instance, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if s.client == nil {
		return nil, fmt.Errorf("tao computer service is not configured")
	}
	return s.client.List(ctx, taoKey, opts)
}

// Get refreshes Tao state and advances the Computer lifecycle.
func (s *Service) Get(ctx context.Context, taoKey, instanceID string) (*PurchaseResult, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if s.client == nil || s.computers == nil {
		return nil, fmt.Errorf("tao computer service is not configured")
	}
	instance, err := s.client.Get(ctx, taoKey, instanceID)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == 404 {
			if existing := s.getComputerByInstance(ctx, instanceID); isDisconnected(existing) {
				return &PurchaseResult{Computer: existing}, ErrInstanceDeleted
			}
			result, updateErr := s.computers.CreateOrUpdate(ctx, computertypes.CreateOrUpdateComputerRequest{InstanceID: instanceID, Status: computertypes.StatusReleased})
			if updateErr != nil {
				return nil, updateErr
			}
			return &PurchaseResult{Computer: result.Computer}, ErrInstanceDeleted
		}
		return nil, err
	}
	unlock := s.lockInstance(instanceID)
	defer unlock()
	if existing := s.getComputerByInstance(ctx, instanceID); isDisconnected(existing) {
		return &PurchaseResult{Instance: instance, Computer: existing}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	status := computertypes.StatusProvisioning
	issueToken := false
	switch instance.Status {
	case "pending":
		status = computertypes.StatusProvisioning
	case "running":
		status = computertypes.StatusPending
		issueToken = true
	case "stopped":
		status = computertypes.StatusSuspended
	case "error":
		status = computertypes.StatusError
	case "deleted":
		status = computertypes.StatusReleased
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result, err := s.computers.CreateOrUpdate(ctx, computertypes.CreateOrUpdateComputerRequest{
		InstanceID:     instanceID,
		Status:         status,
		IssueNodeToken: issueToken,
	})
	if err != nil {
		return nil, err
	}
	if issueToken && s.tai != nil {
		computer := result.Computer
		target := SSHTargetFrom(instance)
		controlKey := s.controlKeyFor(computer)
		if controlKey == nil {
			return nil, fmt.Errorf("%w: %v", ErrTaiStart, ErrTaiControlKey)
		}
		target.PrivateKey = controlKey.PrivateKey
		dataDir := ""
		if computer.Metadata != nil {
			dataDir, _ = computer.Metadata["data_dir"].(string)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.tai.Bootstrap(ctx, target, computertypes.BootstrapRequest{
			NodeID: computer.NodeID, NodeToken: result.NodeToken, Server: s.serverURL, DataDir: dataDir,
		}); err != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if current := s.getComputerByInstance(ctx, instanceID); isDisconnected(current) {
				return nil, fmt.Errorf("%w: %v", ErrTaiStart, err)
			}
			_, _ = s.computers.CreateOrUpdate(ctx, computertypes.CreateOrUpdateComputerRequest{InstanceID: instanceID, Status: computertypes.StatusError})
			return nil, fmt.Errorf("%w: %v", ErrTaiStart, err)
		}
		if err := s.tai.Start(ctx, target, StartTaiRequestFor(computer, result.NodeToken, s.serverURL)); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			// `tai start` is a background command. A slow/closed SSH session
			// can report an error after the remote Tai has registered; only
			// mark the Computer failed if it did not reach online.
			if current, getErr := s.computers.Get(ctx, computer.ID); getErr == nil && current != nil && current.Status == computertypes.StatusOnline {
				return &PurchaseResult{Instance: instance, Computer: current}, nil
			}
			if current := s.getComputerByInstance(ctx, instanceID); isDisconnected(current) {
				return nil, fmt.Errorf("%w: %v", ErrTaiStart, err)
			}
			_, _ = s.computers.CreateOrUpdate(ctx, computertypes.CreateOrUpdateComputerRequest{
				InstanceID: instanceID, Status: computertypes.StatusError,
			})
			return nil, fmt.Errorf("%w: %v", ErrTaiStart, err)
		}
	}
	return &PurchaseResult{Instance: instance, Computer: result.Computer}, nil
}

// nodeTokenRotator is implemented by the real Computer service. Test doubles
// and lightweight implementations may omit it; ReconnectCloud then fails
// explicitly instead of silently reusing a stale credential.
type nodeTokenRotator interface {
	RotateNodeToken(context.Context, string) (string, time.Time, error)
}

// ReconnectCloud restarts Tai inside an existing cloud host. Unlike local
// reconnect there is no host bootstrap token in the HTTP response.
func (s *Service) ReconnectCloud(ctx context.Context, taoKey, computerID string) (*PurchaseResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.client == nil || s.computers == nil {
		return nil, fmt.Errorf("%w: tao computer service is not configured", ErrCloudStartFailed)
	}
	unlock := s.lockInstance("cloud-reconnect:" + computerID)
	defer unlock()
	computer, err := s.computers.Get(ctx, computerID)
	if err != nil {
		return nil, err
	}
	if computer.ProviderType != "cloud" || computer.InstanceID == "" {
		return nil, fmt.Errorf("%w: computer is not a cloud instance", ErrCloudStartFailed)
	}
	if computer.Status == computertypes.StatusOnline {
		return &PurchaseResult{Computer: computer}, nil
	}
	if s.cloudTasks != nil {
		tasks, err := s.cloudTasks.ListActiveByComputer(ctx, computer.ID)
		if err != nil {
			return nil, fmt.Errorf("%w: inspect cloud tasks: %v", ErrCloudStartFailed, err)
		}
		if len(tasks) > 0 {
			return nil, fmt.Errorf("%w: %s", ErrCloudTaskInProgress, tasks[0].ID)
		}
	}
	// A pending reconnect already rotated the token and launched the host
	// process. Retrying must not rotate again: doing so invalidates the
	// process that is still starting and causes a duplicate-instance failure.
	if computer.Status == computertypes.StatusPending {
		return &PurchaseResult{Computer: computer}, nil
	}
	instance, err := s.client.Get(ctx, taoKey, computer.InstanceID)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == 404 {
			return nil, fmt.Errorf("%w: %s", ErrCloudInstanceReleased, computer.InstanceID)
		}
		return nil, wrapProviderError("reconnect", computer.InstanceID, "", err)
	}
	instance, err = s.ensureCloudInstanceRunning(ctx, taoKey, instance)
	if err != nil {
		return nil, err
	}
	if s.tai == nil {
		return nil, fmt.Errorf("%w: Tai controller is not configured", ErrCloudStartFailed)
	}
	controlKey := s.controlKeyFor(computer)
	if controlKey == nil {
		return nil, fmt.Errorf("%w: %v", ErrCloudStartFailed, ErrTaiControlKey)
	}
	target := SSHTargetFrom(instance)
	target.PrivateKey = controlKey.PrivateKey
	rotator, ok := s.computers.(nodeTokenRotator)
	if !ok {
		return nil, fmt.Errorf("%w: node token rotation is unavailable", ErrCloudStartFailed)
	}
	token, _, err := rotator.RotateNodeToken(ctx, computer.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: rotate node token: %v", ErrCloudStartFailed, err)
	}
	previousStatus := computer.Status
	pending, err := s.computers.CreateOrUpdate(ctx, computertypes.CreateOrUpdateComputerRequest{
		InstanceID: computer.InstanceID, Status: computertypes.StatusPending,
	})
	if err != nil {
		return nil, err
	}
	dataDir := ""
	if computer.Metadata != nil {
		dataDir, _ = computer.Metadata["data_dir"].(string)
	}
	if err := s.tai.Bootstrap(ctx, target, computertypes.BootstrapRequest{
		NodeID: computer.NodeID, NodeToken: token, Server: s.serverURL, DataDir: dataDir,
	}); err != nil {
		_, _ = s.computers.CreateOrUpdate(context.Background(), computertypes.CreateOrUpdateComputerRequest{
			ID: computer.ID, Status: previousStatus,
		})
		return nil, fmt.Errorf("%w: bootstrap Tai: %v", ErrCloudStartFailed, err)
	}
	timeout := s.reconnectWaitTime
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	// The start command may time out over SSH after the remote process has
	// already begun booting. Keep the Computer pending and watch for the
	// registration event instead of letting a retry rotate the token.
	go s.waitForCloudRegistration(computer.ID, timeout)
	if err := s.tai.Start(ctx, target, StartTaiRequestFor(computer, token, s.serverURL)); err != nil {
		// A slow SSH session can report failure after the node registered.
		if current, getErr := s.computers.Get(ctx, computer.ID); getErr == nil && current != nil && current.Status == computertypes.StatusOnline {
			return &PurchaseResult{Instance: instance, Computer: current}, nil
		}
		return nil, fmt.Errorf("%w: start Tai: %v", ErrCloudStartFailed, err)
	}
	return &PurchaseResult{Instance: instance, Computer: pending.Computer}, nil
}

// waitForCloudRegistration turns a permanently pending reconnect into a
// visible error. It never overwrites a newer user state such as disconnected.
func (s *Service) waitForCloudRegistration(computerID string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			current, err := s.computers.Get(context.Background(), computerID)
			if err != nil || current == nil || current.Status != computertypes.StatusPending {
				return
			}
			_, err = s.computers.CreateOrUpdate(context.Background(), computertypes.CreateOrUpdateComputerRequest{
				ID: computerID, Status: computertypes.StatusError,
			})
			if err != nil {
				log.Error("[cloud-reconnect] mark registration timeout %s failed: %v", computerID, err)
				return
			}
			log.Error("[cloud-reconnect] registration timeout computer_id=%s: %v", computerID, ErrCloudRegisterTimeout)
			return
		case <-ticker.C:
			current, err := s.computers.Get(context.Background(), computerID)
			if err != nil {
				log.Warn("[cloud-reconnect] poll %s failed: %v", computerID, err)
				continue
			}
			if current == nil {
				return
			}
			switch current.Status {
			case computertypes.StatusOnline:
				log.Info("[cloud-reconnect] node registered computer_id=%s", computerID)
				return
			case computertypes.StatusDisconnected, computertypes.StatusReleased:
				return
			}
		}
	}
}

// cloudInstanceProviderError converts a Tao instance state error into the
// same provider error contract used for direct Tao HTTP errors. It is needed
// when Tao GET returns 200 with instance.status=error instead of HTTP 402.
func cloudInstanceProviderError(instance *Instance) error {
	if instance == nil {
		return fmt.Errorf("%w: Tao instance is missing", ErrCloudStartFailed)
	}
	code := strings.TrimSpace(instance.LastError)
	message := code
	status := 0
	if strings.Contains(strings.ToLower(code), "insufficient_credit") || strings.Contains(strings.ToLower(code), "insufficient_balance") {
		code = "insufficient_credit"
		message = "insufficient balance"
		status = 402
	}
	if code == "" {
		code = "instance_error"
		message = "Tao instance is in error"
	}
	return fmt.Errorf("%w: %w", ErrCloudStartFailed, &ProviderError{
		Operation: "reconnect", Status: status, Code: code, Message: message,
		InstanceID: instance.InstanceID,
	})
}

func (s *Service) ensureCloudInstanceRunning(ctx context.Context, taoKey string, instance *Instance) (*Instance, error) {
	if instance == nil {
		return nil, fmt.Errorf("%w: Tao instance is missing", ErrCloudStartFailed)
	}
	switch instance.Status {
	case "running":
		return instance, nil
	case "pending", "provisioning":
		return nil, fmt.Errorf("%w: Tao instance is still %s", ErrCloudTaskInProgress, instance.Status)
	case "deleted":
		return nil, fmt.Errorf("%w: %s", ErrCloudInstanceReleased, instance.InstanceID)
	case "error":
		return nil, cloudInstanceProviderError(instance)
	case "stopped":
		started, err := s.client.Action(ctx, taoKey, instance.InstanceID, "start")
		if err != nil {
			return nil, wrapProviderError("reconnect", instance.InstanceID, "", err)
		}
		if started != nil && started.Status == "running" {
			return started, nil
		}
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
			current, err := s.client.Get(ctx, taoKey, instance.InstanceID)
			if err != nil {
				return nil, wrapProviderError("reconnect", instance.InstanceID, "", err)
			}
			if current.Status == "running" {
				return current, nil
			}
			if current.Status == "deleted" {
				return nil, fmt.Errorf("%w: %s", ErrCloudInstanceReleased, current.InstanceID)
			}
			if current.Status == "error" {
				return nil, cloudInstanceProviderError(current)
			}
		}
		return nil, fmt.Errorf("%w: Tao instance did not start in time", ErrCloudStartFailed)
	default:
		return nil, fmt.Errorf("%w: unsupported Tao instance status %s", ErrCloudStartFailed, instance.Status)
	}
}

// Action sends start/stop/reboot to Tao and advances Computer state.
func (s *Service) Action(ctx context.Context, taoKey, instanceID, action string) (*PurchaseResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.client == nil || s.computers == nil {
		return nil, fmt.Errorf("tao computer service is not configured")
	}
	if action != "start" && action != "stop" && action != "reboot" {
		return nil, fmt.Errorf("%w: unsupported action", ErrInvalidAction)
	}
	instance, err := s.client.Action(ctx, taoKey, instanceID, action)
	if err != nil {
		return nil, err
	}
	status := computertypes.StatusPending
	if action == "stop" {
		status = computertypes.StatusSuspended
	}
	result, err := s.computers.CreateOrUpdate(ctx, computertypes.CreateOrUpdateComputerRequest{
		InstanceID: instanceID, Status: status,
	})
	if err != nil {
		return nil, err
	}
	return &PurchaseResult{Instance: instance, Computer: result.Computer}, nil
}

// Delete deletes a Tao host and releases the Computer record.
func (s *Service) Delete(ctx context.Context, taoKey, instanceID string) (*PurchaseResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.client == nil || s.computers == nil {
		return nil, fmt.Errorf("tao computer service is not configured")
	}
	if err := s.client.Delete(ctx, taoKey, instanceID); err != nil {
		return nil, err
	}
	result, err := s.computers.CreateOrUpdate(ctx, computertypes.CreateOrUpdateComputerRequest{
		InstanceID: instanceID, Status: computertypes.StatusReleased,
	})
	if err != nil {
		return nil, err
	}
	return &PurchaseResult{Computer: result.Computer}, nil
}

// SSHTargetFrom builds an SSH target from a Tao instance.
func SSHTargetFrom(instance *Instance) computertypes.SSHTarget {
	if instance == nil {
		return computertypes.SSHTarget{}
	}
	return computertypes.SSHTarget{Host: instance.SSH.Host, Port: instance.SSH.Port, User: instance.SSH.User}
}

// StartTaiRequestFor builds the V2 tai start request.
func StartTaiRequestFor(computer *computertypes.Computer, token, serverURL string) computertypes.StartTaiRequest {
	dataDir := ""
	sandboxImage := ""
	if computer != nil && computer.Metadata != nil {
		if value, ok := computer.Metadata["data_dir"].(string); ok {
			dataDir = value
		}
		if value, ok := computer.Metadata["sandbox_image"].(string); ok {
			sandboxImage = value
		}
	}
	nodeID := ""
	if computer != nil {
		nodeID = computer.NodeID
	}
	return computertypes.StartTaiRequest{
		NodeID: nodeID, DataDir: dataDir, ServerURL: serverURL, NodeToken: token,
		SandboxImage: sandboxImage,
		LogLevel:     "info", LogFormat: "text", ShutdownTimeout: 30 * time.Second,
	}
}

func (s *Service) lockInstance(instanceID string) func() {
	value, _ := s.locks.LoadOrStore(instanceID, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func computerName(req PurchaseRequest) string {
	if req.Computer.Name != "" {
		return req.Computer.Name
	}
	if req.Name != "" {
		return req.Name
	}
	return "cloud-computer"
}

func scopeFor(req PurchaseRequest) string {
	if req.TeamID != "" {
		return computertypes.ScopeTeam
	}
	return computertypes.ScopeUser
}
