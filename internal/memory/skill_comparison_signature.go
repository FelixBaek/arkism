package memory

import (
	"encoding/hex"
	"math"
)

// A coarse, scoped comparison of already indexed approved versions. Expose no
// raw vector, content or provider address. A missing or stale index is optional.
type skillComparisonSignature struct {
	Space string `json:"space"`
	Bits  string `json:"bits"`
}

func comparisonSignature(version Record) *skillComparisonSignature {
	e := version.Embedding
	if version.Sensitivity == "restricted" || version.ContentErased || version.PrivacyQuarantined {
		return nil
	}
	if e == nil || e.Space == "" || e.Dimension != VectorDimension || len(e.Vector) != 1024 || e.ContentHash != ContentHash(recordContent(version)) {
		return nil
	}
	var bits [32]byte
	nonzero := false
	for i := 0; i < 256; i++ {
		// Use all four quarters of the normalized embedding for each sign bit.
		value := e.Vector[i] - e.Vector[i+256] + e.Vector[i+512] - e.Vector[i+768]
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil
		}
		if value != 0 {
			nonzero = true
		}
		if value > 0 {
			bits[i/8] |= 1 << uint(i%8)
		}
	}
	if !nonzero {
		return nil
	}
	return &skillComparisonSignature{Space: ContentHash(e.Space), Bits: hex.EncodeToString(bits[:])}
}
