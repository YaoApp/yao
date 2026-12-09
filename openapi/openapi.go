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
	openapillm "github.com/yaoapp/yao/openapi/llm"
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

// Attach mounts the complete OpenAPI surface on router.
//
// This is Yao's composition root. It intentionally contains no endpoint
// implementation: each section below owns its own module and receives only the
// shared dependencies it needs. The main integration graph is:
//
//	OpenAPI
//	├── well-known / Tai transport (node bootstrap and realtime transport)
//	├── OAuth + ACL                         (identity, scopes, token issuance)
//	├── Computer + Approval + Workspace     (execution target and files)
//	├── Session                            (persistent ACP session + history)
//	├── Share                              (workspace/session sharing)
//	├── Product + Tao                      (catalog, cloud computers, purchase)
//	├── User + Team + OTP + Captcha        (account and access management)
//	├── Events + MCP + App + Job + File    (runtime integrations)
//	├── Messenger + Integrations           (external webhooks)
//	└── Test mode                          (non-production only)
//
// Authentication policy:
//   - OAuth-protected routes use openapi.OAuth.Guard.
//   - Integrations webhooks are public because external platforms authenticate
//     with their own signatures.
//   - Test-mode routes are only mounted outside production.
//
// Services that own background state (Workspace health, Share cleanup) are
// started after their routes are attached so shutdown can be coordinated by
// the application lifecycle.
func (openapi *OpenAPI) Attach(router *gin.Engine) {

	// A nil Config means OpenAPI was not loaded; do not register partial routes.
	if openapi.Config == nil {
		return
	}

	// Every versioned endpoint is mounted below this prefix (normally /v1).
	baseURL := openapi.Config.BaseURL
	group := router.Group(baseURL)

	// Discovery endpoints stay at the root because clients fetch them before
	// they know the API prefix: /.well-known/oauth-authorization-server and
	// /.well-known/yao-transport.
	openapi.attachWellKnown(router)

	// Tai transport handlers share Yao's HTTP port. They carry the node
	// Control/Light/Heavy streams; no separate Tai HTTP listener is started.
	router.Any("/v1/tai/*path", gin.WrapH(taipkg.HTTPHandler()))

	// OAuth 2.1 / OIDC: authorize, token, refresh, revoke, introspection,
	// JWKS, userinfo, dynamic client registration, device flow, PAR and
	// node-token lifecycle.
	openapi.attachOAuth(group)

	// Computer is the execution-target registry. It is shared with Approval,
	// Workspace and Session because those modules must resolve the same
	// Computer/Node identity. Cloud deletion is released through Tao before
	// the local Computer row is removed.
	taoCloudReleaser := openapitao.NewCloudComputerReleaser()
	computerService := computer.New().WithTokens(oauth.OAuth)
	if config.Conf.Tai.Server.Enabled == "true" {
		computerService.WithTaiNodeProvider(taipkg.ComputerProvider{})
	}

	// Tao runtime adapts cloud Computers to the local Computer service and
	// supplies task cancellation, reconnect and status readers for the cloud
	// lifecycle.
	taoRuntime := openapitao.NewRuntime(computerService)
	cloudReconnector := openapitao.NewCloudComputerReconnector(taoRuntime.Service)
	cloudStatus := openapitao.NewCloudComputerStatusReader(taoRuntime.Service)

	// Grants are the common authorization primitive for Computers, Workspaces,
	// Sessions and Shares. They are created here so every downstream module
	// uses the same store.
	grantService := grant.New()
	computerHandler := openapicomputers.AttachWithService(group.Group("/computers"), openapi.OAuth, computerService, grantService, taoCloudReleaser, openapicomputers.CloudLifecycle{
		TaskCanceler: taoRuntime.Service,
		Reconnector:  cloudReconnector,
		StatusReader: cloudStatus,
	})

	// Workspace owns file trees and branches. It uses Grants for access,
	// Computer for placement, and the Tai Workspace runtime for remote I/O.
	workspaceService := workspace.New().
		WithAccess(openapiworkspaces.NewAccess(grantService, computerService)).
		WithComputers(computerService).
		WithRuntime(taipkg.NewWorkspaceRuntime())

	// Approval projects Computer/Workspace share requests through the same
	// Grant service. Workspace sharing is finalized through the share module.
	openapi.attachApprovals(group.Group("/approvals"), computerService, workspaceService, grantService)

	// Session is Yao's persistent control plane for Tai ACP sessions. It shares
	// Computer and Workspace services; its own module owns session metadata,
	// turn history, branches, realtime records and ctrl/data WebSockets.
	openapi.attachSessions(group.Group("/sessions"), computerService, workspaceService)

	// Share issues short-lived workspace share links/tokens. The local file
	// store is the temporary implementation for shared archives.
	shareService := sharemodule.NewService().
		WithTokens(openapishare.NewOTPTokenStore()).
		WithAdmin(func(ctx context.Context, p sharemodule.Principal) bool {
			return workspaceService.IsAdmin(ctx, workspace.Principal{UserID: p.UserID, TeamID: p.TeamID})
		})
	shareService.Register(openapiworkspaces.NewWorkspaceShareProvider(workspaceService, openapiworkspaces.NewLocalShareFileStore("")))
	openapiworkspaces.Attach(group.Group("/workspaces"), openapi.OAuth, workspaceService, grantService, shareService)
	openapishare.Attach(group.Group("/shares"), openapi.OAuth, shareService)
	computerHandler.WorkspaceCascade = openapiworkspaces.NewCascade(workspaceService)

	// Background workers: Workspace health refreshes remote node status;
	// Share cleanup removes expired tokens and temp files.
	go workspaceService.RunHealthWorker(context.Background(), 5*time.Minute)
	go shareService.RunCleanup(context.Background(), 10*time.Minute)

	// Product catalog is source-neutral. The Tao adapter registers itself as
	// one provider; the same catalog is consumed by the Tao cloud flow.
	products := product.NewService()
	openapiproducts.Attach(group.Group("/products"), openapi.OAuth, products)

	// Tao cloud computer purchase and fulfillment endpoints.
	openapitao.Attach(group.Group("/tao"), openapi.OAuth, products, taoRuntime)

	// Small, self-contained integration endpoints. Each Attach owns its route
	// guards and scopes; they do not share mutable service state with Session.
	hello.Attach(group.Group("/helloworld"), openapi.OAuth)
	dsl.Attach(group.Group("/dsl"), openapi.OAuth)
	file.Attach(group.Group("/file"), openapi.OAuth)
	job.Attach(group.Group("/job"), openapi.OAuth)
	captcha.Attach(group.Group("/captcha"), openapi.OAuth)

	// Account, team, passwordless login and tenant-facing APIs.
	user.Attach(group.Group("/user"), openapi.OAuth)
	team.Attach(group.Group("/team"), openapi.OAuth)
	otp.Attach(group.Group("/otp"), openapi.OAuth)

	// Messenger routes use the normal OAuth guard. Integration webhooks are
	// mounted without OAuth because the external platform authenticates its
	// own payload (for example with a webhook secret/signature).
	messenger.Attach(group.Group("/messenger"), openapi.OAuth)
	openintegrations.Attach(group.Group("/integrations"))

	// System event WebSocket for cross-module events (session status, tasks,
	// approvals, etc.). Session-specific ctrl/data streams stay under
	// /sessions/{id}/....
	openapiEvent.Attach(group.Group("/events"), openapi.OAuth)

	// Read-only LLM catalog backed by the DB-backed yao/llm registry.
	// Credentials are never returned by these routes.
	openapillm.Attach(group.Group("/llm"), openapi.OAuth)

	// MCP server and App UI metadata (menus, themes, pages).
	mcp.Attach(group.Group("/mcp"), openapi.OAuth)
	app.Attach(group.Group("/app"), openapi.OAuth)

	// Test-only helpers. Never mount these in production, regardless of the
	// TestMode flag.
	if config.Conf.TestMode && config.Conf.Mode != "production" {
		testmode.Attach(group.Group("/test"))
	}

	// Custom handlers (Defined by developer)

}
