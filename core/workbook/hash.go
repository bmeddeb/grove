package workbook

import "github.com/bmeddeb/grove/core/canonical"

// ContentHash returns the hex SHA-256 of the normalized, canonically serialized
// envelope. Normalization (NFC text, sorted sparse cells, no empty cells) is applied
// first so equivalent workbooks hash identically. It uses the same platform
// serializer and digest as the document core.
func ContentHash(e *Envelope) (string, error) {
	n := e.Clone()
	Normalize(n)
	return canonical.Hash(n)
}