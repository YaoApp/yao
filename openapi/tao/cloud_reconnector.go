package tao

import (
	"context"
	"errors"
	"fmt"

	computertypes "github.com/yaoapp/yao/modules/computer/types"
	taocomputer "github.com/yaoapp/yao/modules/tao/computer"
	oauthtypes "github.com/yaoapp/yao/openapi/oauth/types"
	"github.com/yaoapp/yao/openapi/user"
)

// CloudComputerReconnector restarts Tai on an existing cloud host. It is
// deliberately separate from the local reconnect path: cloud Computers do not
// return a host bootstrap token.
type CloudComputerReconnector struct {
	service *taocomputer.Service
}

// NewCloudComputerReconnector binds the shared Tao runtime to the reconnect
// HTTP adapter. It must not create a second taocomputer.Service.
func NewCloudComputerReconnector(service *taocomputer.Service) *CloudComputerReconnector {
	return &CloudComputerReconnector{service: service}
}

// ReconnectCloud returns the uniform reconnect response for a cloud Computer.
func (r *CloudComputerReconnector) ReconnectCloud(ctx context.Context, info *oauthtypes.AuthorizedInfo, computer *computertypes.Computer) (*computertypes.ReconnectResult, error) {
	if r == nil || r.service == nil {
		return nil, errors.New("cloud reconnect is not configured")
	}
	if computer == nil || computer.ProviderType != "cloud" {
		return nil, fmt.Errorf("%w: computer is not cloud", taocomputer.ErrCloudStartFailed)
	}
	if computer.Status == computertypes.StatusOnline {
		return &computertypes.ReconnectResult{
			Computer: computer, ComputerID: computer.ID, NodeID: computer.NodeID, AlreadyOnline: true,
		}, nil
	}
	key, err := user.ResolveTaoBillingKey(ctx, info)
	if err != nil {
		return nil, err
	}
	result, err := r.service.ReconnectCloud(ctx, key, computer.ID)
	if err != nil {
		return nil, err
	}
	return &computertypes.ReconnectResult{
		Computer:   result.Computer,
		ComputerID: result.Computer.ID,
		NodeID:     result.Computer.NodeID,
	}, nil
}
