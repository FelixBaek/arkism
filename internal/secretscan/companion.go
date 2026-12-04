package secretscan

import (
	"crypto/sha256"
	"encoding/binary"
	"sync"
)

// A bounded process-local decision cache for repeated reads of pinned files.
// The key covers the actual path and bytes. No caller-supplied hash or plaintext
// is retained. A process restart on upgrade naturally invalidates all decisions.
type companionDecision struct {
	key           [sha256.Size]byte
	pathLength    int
	protectedName bool
	protectedBody bool
}

var companionDecisions struct {
	sync.Mutex
	entries [4096]companionDecision
}

// Companion checks the same path and text together at import and at read time.
// A protected name cannot be returned even in a hash-only manifest.
func Companion(path, body string) (protectedName, protectedBody bool) {
	text := path + "\n" + body
	key := sha256.Sum256([]byte(text))
	i := int(binary.BigEndian.Uint16(key[:2])) % len(companionDecisions.entries)
	companionDecisions.Lock()
	cached := companionDecisions.entries[i]
	companionDecisions.Unlock()
	if cached.key == key && cached.pathLength == len(path) {
		return cached.protectedName, cached.protectedBody
	}
	protectedBody = Contains(text)
	protectedName = protectedBody && Contains(path)
	companionDecisions.Lock()
	companionDecisions.entries[i] = companionDecision{key, len(path), protectedName, protectedBody}
	companionDecisions.Unlock()
	return protectedName, protectedBody
}
