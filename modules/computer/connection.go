package computer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yaoapp/gou/model"
	"github.com/yaoapp/yao/config"
	"github.com/yaoapp/yao/modules/computer/types"
	"github.com/yaoapp/yao/openapi/oauth"
)

// NodeTokenService is the node-token subset used by Connect/Delete.
type NodeTokenService interface {
	IssueNodeToken(context.Context, oauth.IssueRequest) (*oauth.NodeToken, error)
	RotateNodeToken(context.Context, string) (*oauth.NodeToken, error)
	RevokeNodeTokenByComputer(context.Context, string) error
}

// WithTokens sets the node token service (useful for tests).
func (s *Service) WithTokens(tokens NodeTokenService) *Service {
	s.tokens = tokens
	return s
}

// Connect creates a local computer and issues its first node token.
func (s *Service) Connect(ctx context.Context, req types.ConnectRequest) (*types.ConnectResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if req.Visibility == "" {
		req.Visibility = types.VisibilityPrivate
	}
	if !validVisibility(req.Visibility) {
		return nil, fmt.Errorf("%w: invalid visibility", ErrInvalid)
	}
	if req.Scope == "" {
		req.Scope = types.ScopeUser
	}
	if req.Scope == types.ScopeUser && req.UserID == "" {
		return nil, fmt.Errorf("%w: user_id is required", ErrInvalid)
	}
	if req.Scope == types.ScopeTeam && req.TeamID == "" {
		return nil, fmt.Errorf("%w: team_id is required", ErrInvalid)
	}
	m, err := s.modelOrErr()
	if err != nil {
		return nil, err
	}
	var nodeID string
	for i := 0; i < 10; i++ {
		candidate := NewNodeID()
		rows, err := m.Get(modelQueryBy("node_id", candidate))
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			nodeID = candidate
			break
		}
	}
	if nodeID == "" {
		return nil, fmt.Errorf("%w: cannot allocate node_id", ErrConflict)
	}
	computer, err := s.Create(ctx, types.CreateComputerRequest{
		NodeID:         nodeID,
		Name:           req.Name,
		Scope:          req.Scope,
		Visibility:     req.Visibility,
		Status:         types.StatusPending,
		UserID:         req.UserID,
		TeamID:         req.TeamID,
		DataDir:        req.DataDir,
		LeaseSource:    req.LeaseSource,
		LeaseExpiresAt: req.LeaseExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	if s.tokens == nil && oauth.OAuth != nil {
		s.tokens = oauth.OAuth
	}
	if s.tokens == nil {
		_ = s.DeleteRecord(ctx, computer.ID)
		return nil, fmt.Errorf("%w: node token service is not configured", ErrInvalid)
	}
	token, err := s.tokens.IssueNodeToken(ctx, oauth.IssueRequest{
		ComputerID: computer.ID,
		NodeID:     computer.NodeID,
		Scope:      computer.Scope,
		Visibility: computer.Visibility,
		UserID:     computer.UserID,
		TeamID:     computer.TeamID,
	})
	if err != nil {
		_ = s.DeleteRecord(ctx, computer.ID)
		return nil, fmt.Errorf("issue node token: %w", err)
	}
	server, port := connectionEndpoint()
	publishComputerLifecycle(ctx, EventComputerPending, computer)
	return &types.ConnectResult{
		Computer:      computer,
		ComputerID:    computer.ID,
		NodeID:        computer.NodeID,
		NodeToken:     token.Token,
		ExpiresAt:     token.ExpiresAt,
		TransportPort: port,
		Server:        server,
		Protocols:     []string{"HTTP/2", "HTTP/3"},
	}, nil
}

// Disconnect closes the Tai transport for a computer and marks it disconnected.
// The node token is retained so Reconnect can rotate it. The operation is
// idempotent once the computer is already disconnected.
func (s *Service) Disconnect(ctx context.Context, computerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	computer, err := s.Get(ctx, computerID)
	if err != nil {
		return err
	}
	if computer.Status == types.StatusDisconnected || computer.Status == types.StatusError {
		// An existing provisioning failure stays visible; do not turn it into
		// a user-initiated disconnect.
		return nil
	}
	// Persist the user's disconnect intent before asking Tai to close the
	// transport. Otherwise a synchronous OnDisconnect event can read the old
	// online status and race an offline write after we return.
	if err := s.setStatus(ctx, computerID, types.StatusDisconnected); err != nil {
		return err
	}
	if controller, ok := s.taiNodes.(types.TaiNodeController); ok {
		return controller.Disconnect(ctx, computer.NodeID, "disconnect requested")
	}
	return nil
}

// Reconnect returns the host bootstrap payload and moves the computer to
// pending. An online computer is left untouched and reported as already online.
func (s *Service) Reconnect(ctx context.Context, computerID string) (*types.ReconnectResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	computer, err := s.Get(ctx, computerID)
	if err != nil {
		return nil, err
	}
	if computer.ProviderType == "cloud" {
		return nil, fmt.Errorf("%w: cloud reconnect requires a provider-specific path", ErrNotSupported)
	}
	server, port := connectionEndpoint()
	if computer.Status == types.StatusOnline {
		return &types.ReconnectResult{
			Computer: computer, ComputerID: computer.ID, NodeID: computer.NodeID,
			Server: server, TransportPort: port, AlreadyOnline: true,
		}, nil
	}
	if s.tokens == nil && oauth.OAuth != nil {
		s.tokens = oauth.OAuth
	}
	if s.tokens == nil {
		return nil, fmt.Errorf("%w: node token service is not configured", ErrInvalid)
	}
	token, err := s.rotateOrIssueNodeToken(ctx, computer)
	if err != nil {
		return nil, fmt.Errorf("reconnect node token: %w", err)
	}
	if err := s.setStatus(ctx, computerID, types.StatusPending); err != nil {
		return nil, err
	}
	updated, err := s.Get(ctx, computerID)
	if err != nil {
		return nil, err
	}
	return &types.ReconnectResult{
		Computer:      updated,
		ComputerID:    updated.ID,
		NodeID:        updated.NodeID,
		NodeToken:     token.Token,
		ExpiresAt:     token.ExpiresAt,
		Server:        server,
		TransportPort: port,
		Protocols:     []string{"HTTP/2", "HTTP/3"},
	}, nil
}

// RotateNodeToken rotates (or issues) the active node token and returns its
// secret and expiry. Cloud orchestration uses this when restarting Tai inside
// an existing cloud host.
func (s *Service) RotateNodeToken(ctx context.Context, computerID string) (string, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return "", time.Time{}, err
	}
	computer, err := s.Get(ctx, computerID)
	if err != nil {
		return "", time.Time{}, err
	}
	if s.tokens == nil && oauth.OAuth != nil {
		s.tokens = oauth.OAuth
	}
	if s.tokens == nil {
		return "", time.Time{}, fmt.Errorf("%w: node token service is not configured", ErrInvalid)
	}
	token, err := s.rotateOrIssueNodeToken(ctx, computer)
	if err != nil {
		return "", time.Time{}, err
	}
	return token.Token, token.ExpiresAt, nil
}

func (s *Service) rotateOrIssueNodeToken(ctx context.Context, computer *types.Computer) (*oauth.NodeToken, error) {
	token, err := s.tokens.RotateNodeToken(ctx, computer.ID)
	if err == nil {
		return token, nil
	}
	if !errors.Is(err, oauth.ErrNodeTokenConflict) && !errors.Is(err, oauth.ErrNodeTokenMissing) {
		return nil, err
	}
	return s.tokens.IssueNodeToken(ctx, oauth.IssueRequest{
		ComputerID: computer.ID,
		NodeID:     computer.NodeID,
		Scope:      computer.Scope,
		Visibility: computer.Visibility,
		UserID:     computer.UserID,
		TeamID:     computer.TeamID,
	})
}

// CloseTransport sends a hard disconnect request to Tai. It is used by Delete
// after the node token has been revoked. A missing node is a no-op.
func (s *Service) CloseTransport(ctx context.Context, computerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	computer, err := s.Get(ctx, computerID)
	if err != nil {
		return err
	}
	if controller, ok := s.taiNodes.(types.TaiNodeController); ok {
		return controller.Disconnect(ctx, computer.NodeID, "delete requested")
	}
	return nil
}

func connectionEndpoint() (string, int) {
	host := config.Conf.Host
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d", host, config.Conf.Port), transportPort()
}

func (s *Service) setStatus(ctx context.Context, computerID, status string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m, err := s.modelOrErr()
	if err != nil {
		return err
	}
	current, err := s.Get(ctx, computerID)
	if err != nil {
		return err
	}
	if err := m.Update(computerID, map[string]interface{}{"status": status}); err != nil {
		return err
	}
	if current.Status != status {
		updated := *current
		updated.Status = status
		publishComputerStatus(ctx, &updated)
	}
	return nil
}

func modelQueryBy(column string, value interface{}) model.QueryParam {
	return model.QueryParam{Wheres: []model.QueryWhere{{Column: column, Value: value}}}
}

func transportPort() int {
	if config.Conf.Tai.Server.TransportPort > 0 {
		return config.Conf.Tai.Server.TransportPort
	}
	return 6099
}
