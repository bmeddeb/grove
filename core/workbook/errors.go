package workbook

import "fmt"

// Stable error codes returned by validation and command execution. They mirror the
// document core's conventions so clients and agents switch on Code uniformly across
// Grove content types. Message is human-readable detail.
//
// The wire strings are a shared cross-unit contract and are bound by the conformance
// corpus, so they are intentionally generic ("node", "offset") and must not be
// renamed (GROVE-52). The workbook-local aliases below give the same values names
// that read naturally for sheets and coordinates; use whichever reads best at the
// call site — both produce identical wire codes.
const (
	CodeInvalidSchema  = "invalid_schema"
	CodeInvalidCommand = "invalid_command"
	CodeInvalidTarget  = "invalid_target"
	CodeInvalidOffset  = "invalid_offset"  // workbook: a row/column coordinate is out of range
	CodeNodeNotFound   = "node_not_found"  // workbook: the referenced sheet does not exist
	CodeInvalidValue   = "invalid_value"   // cell value is not a JSON scalar
)

// Workbook-local aliases for the generic wire codes above. They are equal to the
// same stable strings, so they never change the wire contract or the corpus.
const (
	CodeInvalidCoordinate = CodeInvalidOffset // a cell/range coordinate is out of range
	CodeSheetNotFound     = CodeNodeNotFound  // the targeted sheet ID is absent
)

// Error is a typed Grove workbook error.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}