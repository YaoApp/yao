package tao

import (
	"context"
	"log"
	"time"

	modulecomputer "github.com/yaoapp/yao/modules/computer"
	taocomputer "github.com/yaoapp/yao/modules/tao/computer"
	taipkg "github.com/yaoapp/yao/tai"
)

// Runtime is the single process-level Tao cloud runtime. It is built once by
// the OpenAPI composition root and shared by purchase routes, Computer
// lifecycle handlers, reconnect, and the cloud worker.
type Runtime struct {
	Service *taocomputer.Service
	Keys    taocomputer.KeyResolver
}

// NewRuntime builds the Tao service around an already-created Computer service.
func NewRuntime(computers *modulecomputer.Service) *Runtime {
	go computers.RunLeaseSweeper(context.Background(), time.Minute)
	serverURL, serverURLErr := taipkg.CloudServerURL()
	if serverURLErr != nil {
		log.Printf("[Tai] cloud-reachable server URL is not configured: %v", serverURLErr)
	}
	service := taocomputer.NewService(taocomputer.NewClient(""), computers).
		WithTai(modulecomputer.NewSSHTaiController()).
		WithServerURL(serverURL).
		WithProducts(taocomputer.ModelProductWriter{})
	if controlKey, err := taocomputer.LoadControlKey(); err != nil {
		log.Printf("[Tai] control key is not available: %v", err)
	} else {
		service.WithControlKey(controlKey)
	}
	keys := taocomputer.ModelKeyResolver{}
	service.WithCloudTasks(taocomputer.CloudTaskModelStore()).WithTaskKeyResolver(keys)
	service.StartCloudWorker(context.Background())
	return &Runtime{Service: service, Keys: keys}
}
