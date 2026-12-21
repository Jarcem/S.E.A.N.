package domain

import (
	crand "crypto/rand"
	"encoding/hex"
)

// NewID returns a short random identifier with a stable type prefix.
func NewID(prefix string) string {
	b := make([]byte, 12)
	if _, err := crand.Read(b); err != nil {
		panic("sean: crypto/rand unavailable: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(b)
}
