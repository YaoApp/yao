package workspaces

import "github.com/yaoapp/yao/openapi/oauth/acl"

func init() {
	acl.Register(
		&acl.ScopeDefinition{
			Name:        "workspace:workspaces:read:all",
			Description: "Read all workspaces, branches, files, and history",
			Endpoints: []string{
				"GET /workspaces", "GET /workspaces/:id",
				"GET /workspaces/:id/branches", "GET /workspaces/:id/branches/:branch/log",
				"GET /workspaces/:id/history", "GET /workspaces/:id/commits/:commit_id",
				"GET /workspaces/:id/files", "GET /workspaces/:id/files/content",
				"GET /workspaces/:id/files/preview",
			},
		},
		&acl.ScopeDefinition{
			Name:        "workspace:workspaces:write:all",
			Description: "Create/update workspaces, branches, and files",
			Endpoints: []string{
				"POST /workspaces", "PATCH /workspaces/:id",
				"POST /workspaces/reconcile",
				"POST /workspaces/:id/branches",
				"POST /workspaces/:id/branches/:name/commit",
				"POST /workspaces/:id/branches/:name/rollback",
				"POST /workspaces/:id/merge",
				"PUT /workspaces/:id/files/content",
				"DELETE /workspaces/:id/files",
				"POST /workspaces/:id/files/mkdir",
				"POST /workspaces/:id/files/rename",
				"POST /workspaces/:id/files/upload-init",
				"PUT /workspaces/:id/files/upload-chunk",
				"POST /workspaces/:id/files/upload-complete",
			},
		},
		&acl.ScopeDefinition{
			Name:        "workspace:workspaces:delete:all",
			Description: "Delete workspaces, branches, and grants",
			Endpoints: []string{
				"DELETE /workspaces/:id",
				"DELETE /workspaces/:id/branches/:name",
				"GET /workspaces/:id/grants",
				"DELETE /workspaces/:id/grants/:grant_id",
			},
		},
		&acl.ScopeDefinition{
			Name:        "workspace:workspaces:files:all",
			Description: "Manage files in all workspaces",
			Endpoints: []string{
				"GET /workspaces/:id/files", "GET /workspaces/:id/files/content",
				"PUT /workspaces/:id/files/content", "DELETE /workspaces/:id/files",
				"GET /workspaces/:id/files/preview", "POST /workspaces/:id/files/mkdir",
				"POST /workspaces/:id/files/rename", "POST /workspaces/:id/files/upload-init",
				"PUT /workspaces/:id/files/upload-chunk", "POST /workspaces/:id/files/upload-complete",
			},
		},
	)
}
