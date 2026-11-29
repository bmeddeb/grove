package workbook

import "fmt"

// Stable error codes returned by validation and command execution. They mirror the
// document core's conventions so clients and agents switch on Code uniformly across
// Grove content types. Message is human-readable detail.
const (
	CodeInvalidSchema  = "invalid_schema"
	CodeInvalidCommand = "invalid_command"
	CodeInvalidTarget  = "invalid_target"
	CodeInvalidOffset  = "invalid_offset"
	CodeNodeNotFound   = "node_not_found" // referenced sheet does not exist
	CodeInvalidValue   = "invalid_value"  // cell value is not a JSON scalar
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