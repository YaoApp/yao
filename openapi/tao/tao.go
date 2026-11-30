// Package tao registers the Tao cloud purchase routes.
package tao

import (
	"github.com/gin-gonic/gin"
	"github.com/yaoapp/yao/modules/product"
	"github.com/yaoapp/yao/openapi/oauth/types"
	taoaccount "github.com/yaoapp/yao/openapi/tao/account"
	taocomputers "github.com/yaoapp/yao/openapi/tao/computers"
)

// Attach registers /v1/tao/* routes using the shared process-level runtime.
func Attach(group *gin.RouterGroup, oauth types.OAuth, products *product.Service, runtime *Runtime) {
	if runtime == nil || runtime.Service == nil {
		return
	}
	products.Register(newTaoProductProvider(runtime.Service, runtime.Keys))
	taocomputers.Attach(group.Group("/computers"), oauth, runtime.Service, runtime.Keys)
	taoaccount.Attach(group.Group("/account"), oauth)
	taocomputers.AttachCatalog(group.Group("/catalog"), oauth, runtime.Service, runtime.Keys)
}
