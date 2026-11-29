package document

import "github.com/bmeddeb/grove/core/canonical"

// NormalizeString returns the NFC normalization of s. Grove stores NFC text so
// that equivalent Unicode spellings produce identical snapshots and hashes.
func NormalizeString(s string) string {
	return canonical.NormalizeString(s)
}

// CanonicalJSON serializes v as RFC 8785 (JCS) canonical JSON. It delegates to the
// shared platform serializer so every Grove content type canonicalizes identically.
func CanonicalJSON(v any) ([]byte, error) {
	return canonical.CanonicalJSON(v)
}

// ContentHash returns the hex SHA-256 of the normalized, canonically serialized
// envelope. Normalization (NFC text, merged adjacent equal marks, no empty text
// nodes) is applied first so equivalent documents hash identically.
func ContentHash(e *Envelope) (string, error) {
	n := e.Clone()
	Normalize(n)
	return canonical.Hash(n)
}