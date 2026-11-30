package canonical

import (
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// StreamSafeNonStarters returns the leading and trailing non-starter counts
// used by stream-safe NFC. x/text counts from the compatibility decomposition
// even when it emits canonical text. A positive leading count means the whole
// decomposition is non-starters. Backward-combining runes such as Jamo V/T
// count even with combining class zero.
func StreamSafeNonStarters(r rune) (lead, trail int) {
	if r < utf8.RuneSelf {
		return 0, 0
	}
	dec := norm.NFKD.String(string(r))
	for _, component := range dec {
		if norm.NFKC.PropertiesString(string(component)).BoundaryBefore() {
			lead = 0
			break
		}
		lead++
	}
	if lead > 0 {
		return lead, lead
	}
	for len(dec) > 0 {
		component, size := utf8.DecodeLastRuneInString(dec)
		if norm.NFKC.PropertiesString(string(component)).BoundaryBefore() {
			break
		}
		trail++
		dec = dec[:len(dec)-size]
	}
	return 0, trail
}
