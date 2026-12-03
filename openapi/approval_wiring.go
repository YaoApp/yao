package openapi

import (
	"context"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/kun/log"
	"github.com/yaoapp/yao/modules/approval"
	"github.com/yaoapp/yao/modules/computer"
	"github.com/yaoapp/yao/modules/grant"
	"github.com/yaoapp/yao/modules/workspace"
	openapiApprovals "github.com/yaoapp/yao/openapi/approvals"
	"github.com/yaoapp/yao/openapi/oauth"
	oauthtypes "github.com/yaoapp/yao/openapi/oauth/types"
)

type approvalTeamDirectory struct {
	provider oauthtypes.UserProvider
}

func (d *approvalTeamDirectory) IsTeamOwner(ctx context.Context, teamID, userID string) (bool, error) {
	if d == nil || d.provider == nil {
		return false, nil
	}
	return d.provider.IsTeamOwner(ctx, teamID, userID)
}

func (d *approvalTeamDirectory) TeamOwnerID(ctx context.Context, teamID string) (string, error) {
	if d == nil || d.provider == nil {
		return "", nil
	}
	team, err := d.provider.GetTeam(ctx, teamID)
	if err != nil {
		return "", err
	}
	if team == nil || team["owner_id"] == nil {
		return "", nil
	}
	return fmt.Sprint(team["owner_id"]), nil
}

func (d *approvalTeamDirectory) IsTeamMember(ctx context.Context, teamID, userID string) (bool, error) {
	if d == nil || d.provider == nil {
		return false, nil
	}
	return d.provider.IsTeamMember(ctx, teamID, userID)
}

func (openapi *OpenAPI) attachApprovals(group *gin.RouterGroup, computerService *computer.Service, workspaceService *workspace.Service, grantService *grant.Service) {
	if oauth.OAuth == nil {
		log.Warn("approval: OAuth service is not initialized")
		return
	}
	provider, err := oauth.OAuth.GetUserProvider()
	if err != nil {
		log.Warn("approval: user provider unavailable: %v", err)
	}
	if n, err := grantService.NormalizeActiveKeys(context.Background(), 1000); err != nil {
		log.Warn("approval: active grant key normalization skipped: %v", err)
	} else if n > 0 {
		log.Info("approval: normalized %d legacy active grants", n)
	}
	service := approval.NewService(approval.Options{
		Computers: computerService,
		Teams:     &approvalTeamDirectory{provider: provider},
		Grants:    grantService,
		Targets: []approval.TargetAdapter{
			approval.NewWorkspaceTargetAdapter(workspaceService, &approvalTeamDirectory{provider: provider}, grantService),
		},
	})
	if err := service.Bootstrap(context.Background()); err != nil {
		log.Warn("approval: default flow bootstrap failed: %v", err)
	}
	openapiApprovals.Attach(group, openapi.OAuth, service)
	go service.RunSweeper(context.Background(), time.Minute)
}
