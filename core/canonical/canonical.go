// Package canonical holds the Grove platform's shared canonicalization concerns:
// NFC text normalization and RFC 8785 (JCS) canonical JSON with ECMAScript number
// formatting. Every Grove content type (document, workbook, ...) reuses this one
// serializer so that equivalent content hashes identically across implementations
// and languages. It is deliberately content-agnostic: callers normalize their own
// model first, then canonicalize and hash the result.
package canonical

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

// NormalizeString returns the NFC normalization of s. Grove stores NFC text so
// that equivalent Unicode spellings produce identical snapshots and hashes.
func NormalizeString(s string) string {
	return norm.NFC.String(s)
}

// CanonicalJSON serializes v as RFC 8785 (JCS) canonical JSON: object keys sorted
// by UTF-16 code unit order, no insignificant whitespace, JCS string escaping,
// and ES6-style number formatting. The Grove schemas use integer numbers and
// ASCII keys, which this serializer handles exactly.
func CanonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return canonicalize(raw)
}

// Hash returns the hex SHA-256 of the canonically serialized v. Callers must
// normalize their model before hashing so equivalent content hashes identically.
func Hash(v any) (string, error) {
	raw, err := CanonicalJSON(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func canonicalize(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := encodeCanonical(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeCanonical(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		return writeNumber(buf, x)
	case string:
		writeJSONString(buf, x)
	case []any:
		buf.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := encodeCanonical(buf, e); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return utf16Less(keys[i], keys[j]) })
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeJSONString(buf, k)
			buf.WriteByte(':')
			if err := encodeCanonical(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("canonical: unsupported type %T", v)
	}
	return nil
}

func writeJSONString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString("\\\"")
		case '\\':
			buf.WriteString("\\\\")
		case '\b':
			buf.WriteString("\\b")
		case '\f':
			buf.WriteString("\\f")
		case '\n':
			buf.WriteString("\\n")
		case '\r':
			buf.WriteString("\\r")
		case '\t':
			buf.WriteString("\\t")
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, "\\u%04x", r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

func writeNumber(buf *bytes.Buffer, n json.Number) error {
	s := n.String()
	if i, err := strconv.ParseInt(s, 10, 64); err == nil && withinSafeInteger(float64(i)) {
		buf.WriteString(strconv.FormatInt(i, 10))
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("canonical: invalid number %q", s)
	}
	if f == math.Trunc(f) && withinSafeInteger(f) {
		buf.WriteString(strconv.FormatInt(int64(f), 10))
		return nil
	}
	es, err := formatESNumber(f)
	if err != nil {
		return err
	}
	buf.WriteString(es)
	return nil
}

// formatESNumber renders f exactly as ECMAScript Number::toString (RFC 8785
// §3.2.2.3), so Go and TypeScript serialize identical numbers identically. Go's
// 'g' verb diverges for small/large magnitudes (e.g. 1e-05 vs 0.00001); this
// reproduces the ES digit/exponent rules from the shortest round-trip digits.
func formatESNumber(f float64) (string, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", fmt.Errorf("canonical: non-finite number %v", f)
	}
	if f == 0 {
		return "0", nil // covers -0 too; ES String(-0) === "0"
	}
	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}
	// Shortest round-trip scientific form: d[.ddd]e±XX.
	sci := strconv.FormatFloat(f, 'e', -1, 64)
	mantissa, expPart, ok := strings.Cut(sci, "e")
	if !ok {
		return "", fmt.Errorf("canonical: unexpected float form %q", sci)
	}
	exp, err := strconv.Atoi(expPart)
	if err != nil {
		return "", err
	}
	digits := strings.Replace(mantissa, ".", "", 1)
	k := len(digits)
	n := exp + 1 // value == digits × 10^(n-k)
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k), nil
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:], nil
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits, nil
	default:
		e := n - 1
		expSign := "+"
		if e < 0 {
			expSign = "-"
			e = -e
		}
		m := digits
		if k > 1 {
			m = digits[:1] + "." + digits[1:]
		}
		return sign + m + "e" + expSign + strconv.Itoa(e), nil
	}
}

func withinSafeInteger(f float64) bool {
	const maxSafe = float64(1<<53 - 1)
	return f >= -maxSafe && f <= maxSafe
}

func utf16Less(a, b string) bool {
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}