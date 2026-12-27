// Adapted from workbuddy2api-panel v1.28.18 internal/upstream/cache_key.go (MIT).
// See third_party/workbuddy2api-panel/LICENSE and THIRD_PARTY_NOTICES.md.
package worker

import (
	"crypto/sha256"
	"encoding/hex"
)

func buildCacheKey(uid, conversation string) string {
	uid8 := uid
	if len(uid8) > 8 {
		uid8 = uid8[:8]
	}
	if uid8 == "" {
		uid8 = "-"
	}
	sum := sha256.Sum256([]byte(uid + "|" + conversation))
	convHex := hex.EncodeToString(sum[:16])
	return "wb2a-" + uid8 + "-" + convHex
}
