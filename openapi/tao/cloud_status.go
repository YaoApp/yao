package tao

import (
	"context"
	"errors"

	computertypes "github.com/yaoapp/yao/modules/computer/types"
	taocomputer "github.com/yaoapp/yao/modules/tao/computer"
	oauthtypes "github.com/yaoapp/yao/openapi/oauth/types"
	"github.com/yaoapp/yao/openapi/user"
)

// CloudComputerStatusReader reads live Tao state for a cloud Computer.
type CloudComputerStatusReader struct {
	service *taocomputer.Service
}

func NewCloudComputerStatusReader(service *taocomputer.Service) *CloudComputerStatusReader {
	return &CloudComputerStatusReader{service: service}
}

// CloudStatus queries Tao without changing the local Computer row.
func (r *CloudComputerStatusReader) CloudStatus(ctx context.Context, item *computertypes.Computer) (*computertypes.CloudStatus, error) {
	if r == nil || r.service == nil || item == nil || item.InstanceID == "" {
		return nil, errors.New("cloud status reader is not configured")
	}
	key, err := user.ResolveTaoBillingKey(ctx, &oauthtypes.AuthorizedInfo{UserID: item.UserID, TeamID: item.TeamID})
	if err != nil {
		return nil, err
	}
	result, err := r.service.View(ctx, key, item.InstanceID)
	if err != nil {
		var apiErr *taocomputer.APIError
		if errors.As(err, &apiErr) && apiErr.Status == 404 {
			return &computertypes.CloudStatus{Status: "deleted"}, nil
		}
		return nil, err
	}
	if result == nil || result.Instance == nil {
		return nil, errors.New("cloud status reader returned no instance")
	}
	return &computertypes.CloudStatus{
		Status: result.Instance.Status, LastError: result.Instance.LastError, ExpiresAt: result.Instance.ExpiresAt,
	}, nil
}
