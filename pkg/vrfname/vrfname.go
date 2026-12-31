// Package vrfname derives the names of the intermediate VRFs used by the
// datapath. The reduction of human-readable VRF names to the Linux
// interface-name limit lives in
// github.com/telekom/das-schiff-network-operator/api/vrfname so the API
// webhooks can use it; Reduce, CanReduce and MaxLen delegate to it.
package vrfname

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	apivrfname "github.com/telekom/das-schiff-network-operator/api/vrfname"
)

// MaxLen is the maximum length of a reduced VRF name. It equals the usable
// Linux interface-name length (IFNAMSIZ - 1).
const MaxLen = apivrfname.MaxLen

// sbrPrefix prefixes the name of an SBR (source-based routing) intermediate
// VRF.
const sbrPrefix = "s-"

// l2aPrefix prefixes the name of a Layer2Attachment intermediate VRF. It is
// distinct from sbrPrefix because SBR imports the cluster routing table while
// an L2 attachment must not inherit that reachability.
const l2aPrefix = "l-"

// IntermediateName returns the name of an intermediate VRF for the given key.
//
// For a single-VRF key that still fits within MaxLen it keeps the readable
// "s-<key>" form. Otherwise (a key that would overflow MaxLen, or a multi-VRF
// combo key which contains "+") it falls back to a hash: "s-<hash>", sized to
// fill MaxLen exactly. It is deterministic: the same key always yields the same
// name.
func IntermediateName(key string) string {
	return buildIntermediateName(sbrPrefix, key)
}

// L2AName returns the name of a Layer2Attachment intermediate VRF.
func L2AName(key string) string {
	return buildIntermediateName(l2aPrefix, key)
}

func buildIntermediateName(prefix, key string) string {
	if !strings.Contains(key, "+") {
		if candidate := prefix + key; len(candidate) <= MaxLen {
			return candidate
		}
	}
	sum := sha256.Sum256([]byte(key))
	return prefix + hex.EncodeToString(sum[:])[:MaxLen-len(prefix)]
}

// SBRName returns the name of an SBR intermediate VRF for the given key.
func SBRName(key string) string {
	return IntermediateName(key)
}

// Reduce shortens name to at most MaxLen bytes, see apivrfname.Reduce.
func Reduce(name string) string {
	return apivrfname.Reduce(name)
}

// CanReduce reports whether name can be reduced to at most MaxLen bytes.
func CanReduce(name string) bool {
	return apivrfname.CanReduce(name)
}
