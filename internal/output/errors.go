package output

import (
	"errors"
)

// Typed process exit codes (§9.5).
const (
	ExitOK         = 0
	ExitError      = 1
	ExitUsage      = 2
	ExitConfig     = 3
	ExitNotFound   = 4
	ExitPermission = 5
	ExitConflict   = 6
	ExitNetwork    = 7
	ExitPartial    = 8
	ExitPreview    = 10
)

// CLIError represents a structured user-facing error with a typed exit code.
type CLIError struct {
	Code     string
	ExitCode int
	Message  string
	Hint     string
	Details  any
	Err      error
}

// WithDetails attaches optional structured details for JSON error output and returns e.
func (e *CLIError) WithDetails(details any) *CLIError {
	if e == nil {
		return nil
	}
	e.Details = details
	return e
}

func (e *CLIError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *CLIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// NewError creates a CLIError with the given exit code, machine code, message, and optional hint.
func NewError(exitCode int, code, msg, hint string) *CLIError {
	return &CLIError{
		Code:     code,
		ExitCode: exitCode,
		Message:  msg,
		Hint:     hint,
	}
}

// WrapError creates a CLIError wrapping an underlying cause.
func WrapError(exitCode int, code, msg, hint string, err error) *CLIError {
	return &CLIError{
		Code:     code,
		ExitCode: exitCode,
		Message:  msg,
		Hint:     hint,
		Err:      err,
	}
}

// ExitCodeOf returns the typed exit code for err (ExitOK for nil, ExitError for untyped errors).
func ExitCodeOf(err error) int {
	if err == nil {
		return ExitOK
	}
	var ce *CLIError
	if errors.As(err, &ce) {
		return ce.ExitCode
	}
	return ExitError
}

func defaultErrorCode(exitCode int) string {
	switch exitCode {
	case ExitUsage:
		return "invalid_usage"
	case ExitConfig:
		return "config_error"
	case ExitNotFound:
		return "not_found"
	case ExitPermission:
		return "permission_denied"
	case ExitConflict:
		return "conflict"
	case ExitNetwork:
		return "network_error"
	case ExitPartial:
		return "partial_failure"
	case ExitPreview:
		return "preview"
	default:
		return "error"
	}
}
