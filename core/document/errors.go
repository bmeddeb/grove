package document

import "fmt"

// Stable error codes returned by validation and command execution. Clients and
// agents switch on Code; Message is human-readable detail.
const (
	CodeInvalidSchema  = "invalid_schema"
	CodeUnknownNode    = "unknown_node"
	CodeUnknownMark    = "unknown_mark"
	CodeInvalidOffset  = "invalid_offset"
	CodeNodeNotFound   = "node_not_found"
	CodeInvalidCommand = "invalid_command"
	CodeInvalidTarget  = "invalid_target"
)

// Error is a typed Grove document error.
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