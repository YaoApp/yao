package openapi

import (
	"context"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yaoapp/gou/application"
	"github.com/yaoapp/yao/config"
	"github.com/yaoapp/yao/modules/computer"
	"github.com/yaoapp/yao/modules/grant"
	"github.com/yaoapp/yao/modules/product"
	sharemodule "github.com/yaoapp/yao/modules/share"
	workspace "github.com/yaoapp/yao/modules/workspace"
	"github.com/yaoapp/yao/openapi/app"
	"github.com/yaoapp/yao/openapi/captcha"
	openapicomputers "github.com/yaoapp/yao/openapi/computers"
	"github.com/yaoapp/yao/openapi/dsl"
	openapiEvent "github.com/yaoapp/yao/openapi/event"
	"github.com/yaoapp/yao/openapi/file"
	"github.com/yaoapp/yao/openapi/hello"
	openintegrations "github.com/yaoapp/yao/openapi/integrations"
	"github.com/yaoapp/yao/openapi/job"
	"github.com/yaoapp/yao/openapi/mcp"
	"github.com/yaoapp/yao/openapi/messenger"
	"github.com/yaoapp/yao/openapi/oauth"
	"github.com/yaoapp/yao/openapi/oauth/acl"
	"github.com/yaoapp/yao/openapi/oauth/types"
	"github.com/yaoapp/yao/openapi/otp"
	openapiproducts "github.com/yaoapp/yao/openapi/products"
	"github.com/yaoapp/yao/openapi/response"
	openapishare "github.com/yaoapp/yao/openapi/share"
	openapitao "github.com/yaoapp/yao/openapi/tao"
	"github.com/yaoapp/yao/openapi/team"
	"github.com/yaoapp/yao/openapi/testmode"
	"github.com/yaoapp/yao/openapi/user"
	openapiworkspaces "github.com/yaoapp/yao/openapi/workspaces"
	taipkg "github.com/yaoapp/yao/tai"
)

// Server is the OpenAPI server
var Server *OpenAPI = nil

// OpenAPI is the OpenAPI server
type OpenAPI struct {
	Config *Config     // OpenAPI configuration
	OAuth  types.OAuth // OAuth service interface
}

// Load loads the OpenAPI server from the configuration
func Load(appConfig config.Config) (*OpenAPI, error) {

	var configPath string = filepath.Join("openapi", "openapi.yao")
	var configRaw, err = application.App.Read(configPath)
	if err != nil {
		return nil, err
	}

	// Parse the configuration
	var config Config
	err = application.Parse(configPath, configRaw, &config)
	if err != nil {
		return nil, err
	}

	// Convert the configuration to an OAuth configuration
	oauthConfig, err := config.OAuthConfig(appConfig)
	if err != nil {
		return nil, err
	}

	// Create the OAuth service
	oauthService, err := oauth.NewService(oauthConfig)
	if err != nil {
		return nil, err
	}

	if err := oauthService.BootstrapClients(context.Background(), oauthConfig.Clients); err != nil {
		return nil, err
	}

	// Set the secure cookie configuration for the response package
	// This determines whether to use __Host- prefix and Secure flag for cookies
	response.SetSecureCookieEnabled(oauthConfig.Security.SecureCookie)

	// Load user configurations
	err = user.Load(appConfig)
	if err != nil {
		return nil, err
	}

	// Load the ACL enforcer
	_, err = acl.Load(&acl.Config{
		Enabled:        true,
		PathPrefix:     config.BaseURL,
		Cache:          oauthConfig.Cache,
		Provider:       oauthConfig.UserProvider,
		ClientProvider: oauthConfig.ClientProvider,
	})
	if err != nil {
		return nil, err
	}

	// Initialize OTP service (shares the OAuth store)
	otp.NewService(oauthService.GetStore(), oauthService.GetKeyPrefix())

	// Create the OpenAPI server
	Server = &OpenAPI{Config: &config, OAuth: oauthService}
	return Server, nil
}

// Attach attaches the OpenAPI server to the router
func (openapi *OpenAPI) Attach(router *gin.Engine) {

	// Ignore if the OpenAPI server is not configured
	if openapi.Config == nil {
		return
	}

	// Basic Groups
	baseURL := openapi.Config.BaseURL
	group := router.Group(baseURL)

	// Well-known handlers
	openapi.attachWellKnown(router)

	// Tai transport HTTP handlers use Yao's existing HTTP port. The SDK does
	// not start a separate HTTP listener in Yao.
	router.Any("/v1/tai/*path", gin.WrapH(taipkg.HTTPHandler()))

	// OAuth handlers
	openapi.attachOAuth(group)

	// Computer handlers share one service with the approval projection.
	// Cloud deletion is released through the Tao adapter before the local row
	// is removed.
	taoCloudReleaser := openapitao.NewCloudComputerReleaser()
	computerService := computer.New().WithTokens(oauth.OAuth)
	if config.Conf.Tai.Server.Enabled == "true" {
		computerService.WithTaiNodeProvider(taipkg.ComputerProvider{})
	}
	taoRuntime := openapitao.NewRuntime(computerService)
	cloudReconnector := openapitao.NewCloudComputerReconnector(taoRuntime.Service)
	cloudStatus := openapitao.NewCloudComputerStatusReader(taoRuntime.Service)
	grantService := grant.New()
	computerHandler := openapicomputers.AttachWithService(group.Group("/computers"), openapi.OAuth, computerService, grantService, taoCloudReleaser, openapicomputers.CloudLifecycle{
		TaskCanceler: taoRuntime.Service,
		Reconnector:  cloudReconnector,
		StatusReader: cloudStatus,
	})
	workspaceService := workspace.New().
		WithAccess(openapiworkspaces.NewAccess(grantService, computerService)).
		WithComputers(computerService).
		WithRuntime(taipkg.NewWorkspaceRuntime())
	openapi.attachApprovals(group.Group("/approvals"), computerService, workspaceService, grantService)

	shareService := sharemodule.NewService().
		WithTokens(openapishare.NewOTPTokenStore()).
		WithAdmin(func(ctx context.Context, p sharemodule.Principal) bool {
			return workspaceService.IsAdmin(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID})
		})
	shareService.Register(openapiworkspaces.NewWorkspaceShareProvider(workspaceService, openapiworkspaces.NewLocalShareFileStore("")))
	openapiworkspaces.Attach(group.Group("/workspaces"), openapi.OAuth, workspaceService, grantService, shareService)
	openapishare.Attach(group.Group("/shares"), openapi.OAuth, shareService)
	computerHandler.WorkspaceCascade = openapiworkspaces.NewCascade(workspaceService)
	go workspaceService.RunHealthWorker(context.Background(), 5*time.Minute)
	go shareService.RunCleanup(context.Background(), 10*time.Minute)

	// Product catalog is source-neutral; Tao registers itself as one provider.
	products := product.NewService()
	openapiproducts.Attach(group.Group("/products"), openapi.OAuth, products)

	// Tao cloud purchase handlers
	openapitao.Attach(group.Group("/tao"), openapi.OAuth, products, taoRuntime)

	// Hello World handlers
	hello.Attach(group.Group("/helloworld"), openapi.OAuth)

	// DSL handlers
	dsl.Attach(group.Group("/dsl"), openapi.OAuth)

	// File handlers
	file.Attach(group.Group("/file"), openapi.OAuth)

	// Job Management handlers
	job.Attach(group.Group("/job"), openapi.OAuth)

	// Captcha handlers
	captcha.Attach(group.Group("/captcha"), openapi.OAuth)

	// User handlers
	user.Attach(group.Group("/user"), openapi.OAuth)

	// Team handlers
	team.Attach(group.Group("/team"), openapi.OAuth)

	// Messenger webhook handlers
	messenger.Attach(group.Group("/messenger"), openapi.OAuth)

	// Integrations webhook handlers (public, no OAuth - external platforms push here)
	openintegrations.Attach(group.Group("/integrations"))

	// System event WebSocket (top-level, not under /agent)
	openapiEvent.Attach(group.Group("/events"), openapi.OAuth)

	// MCP Server handlers
	mcp.Attach(group.Group("/mcp"), openapi.OAuth)

	// App handlers (menu, etc.)
	app.Attach(group.Group("/app"), openapi.OAuth)

	// OTP handlers (passwordless authentication)
	otp.Attach(group.Group("/otp"), openapi.OAuth)

	// Test mode endpoints (public, no OAuth guard)
	// Blocked unconditionally in production mode regardless of TestMode flag.
	if config.Conf.TestMode && config.Conf.Mode != "production" {
		testmode.Attach(group.Group("/test"))
	}

	// Custom handlers (Defined by developer)

}
