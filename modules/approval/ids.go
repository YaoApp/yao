package approval

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	gonanoid "github.com/matoous/go-nanoid/v2"
)

const approvalIDAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

type defaultIDs struct{}

// NewApprovalID returns a 32-character approval request ID.
func NewApprovalID() string {
	value, err := gonanoid.Generate(approvalIDAlphabet, 28)
	if err != nil {
		return "apr_" + fallbackID(14, uint64(time.Now().UnixNano()))
	}
	return "apr_" + value
}

// NewFlowID returns a 32-character approval flow ID.
func NewFlowID() string {
	value, err := gonanoid.Generate(approvalIDAlphabet, 28)
	if err != nil {
		return "flw_" + fallbackID(14, uint64(time.Now().UnixNano()))
	}
	return "flw_" + value
}

func fallbackID(size int, seed uint64) string {
	value := make([]byte, size)
	if _, err := rand.Read(value); err == nil {
		return hex.EncodeToString(value)
	}
	return fmt.Sprintf("%0*x", size*2, seed)[:size*2]
}

func (defaultIDs) ApprovalID() string { return NewApprovalID() }
func (defaultIDs) FlowID() string     { return NewFlowID() }
