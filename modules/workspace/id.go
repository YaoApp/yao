package workspace

import (
	"fmt"
	"time"

	gonanoid "github.com/matoous/go-nanoid/v2"
)

const workspaceIDAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

// NewWorkspaceID returns a ws_<28 lowercase alphanumeric> ID.
func NewWorkspaceID() string {
	value, err := gonanoid.Generate(workspaceIDAlphabet, 28)
	if err != nil {
		return fmt.Sprintf("ws_%08x", time.Now().UnixNano()&0xffffffff)
	}
	return "ws_" + value
}
