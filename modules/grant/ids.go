package grant

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	gonanoid "github.com/matoous/go-nanoid/v2"
)

const grantIDAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

// NewGrantID returns a 32-character grant ID.
func NewGrantID() string {
	value, err := gonanoid.Generate(grantIDAlphabet, 28)
	if err != nil {
		return "agr_" + fallbackRandomHex(14, uint64(time.Now().UnixNano()))
	}
	return "agr_" + value
}

func fallbackRandomHex(size int, seed uint64) string {
	value := make([]byte, size)
	if _, err := rand.Read(value); err == nil {
		return hex.EncodeToString(value)
	}
	return fmt.Sprintf("%0*x", size*2, seed)[:size*2]
}
