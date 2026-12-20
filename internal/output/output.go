package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// SchemaVersion is the JSON output envelope version (§9.4).
	SchemaVersion = 1
	// LargeOutputThreshold triggers a stderr hint to use -o FILE (§9.1).
	LargeOutputThreshold = 100 * 1024
)

// Envelope is the top-level JSON output container (§9.4).
type Envelope struct {
	SchemaVersion int    `json:"schema_version"`
	Profile       string `json:"profile,omitempty"`
	Instance      string `json:"instance,omitempty"`
	Data          any    `json:"data"`
}

// PreviewData is the JSON payload for write previews (exit code 10).
type PreviewData struct {
	Preview   bool     `json:"preview"`
	Operation string   `json:"operation"`
	Target    any      `json:"target,omitempty"`
	Changes   any      `json:"changes,omitempty"`
	Warnings  []string `json:"warnings"`
}

type errorEnvelope struct {
	SchemaVersion int          `json:"schema_version"`
	Error         errorPayload `json:"error"`
}

type errorPayload struct {
	Code     string `json:"code"`
	ExitCode int    `json:"exit_code"`
	Message  string `json:"message"`
	Hint     string `json:"hint,omitempty"`
	Details  any    `json:"details,omitempty"`
}

// Writer formats command results and errors to stdout and stderr.
type Writer struct {
	Out  io.Writer
	Err  io.Writer
	JSON bool
}

func normalizeLF(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// MarshalEnvelopeIndented marshals data wrapped in Envelope as indented JSON without HTML escaping.
func MarshalEnvelopeIndented(profile, instance string, data any) ([]byte, error) {
	env := Envelope{
		SchemaVersion: SchemaVersion,
		Profile:       profile,
		Instance:      instance,
		Data:          data,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(env); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteJSON encodes data wrapped in Envelope to Out and emits a hint to Err if >100 KiB.
func (w *Writer) WriteJSON(profile, instance string, data any) error {
	env := Envelope{
		SchemaVersion: SchemaVersion,
		Profile:       profile,
		Instance:      instance,
		Data:          data,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(env); err != nil {
		return err
	}
	if buf.Len() > LargeOutputThreshold && w.Err != nil {
		_, _ = fmt.Fprintln(w.Err, "hint: output is >100 KB; consider -o FILE")
	}
	_, err := w.Out.Write(buf.Bytes())
	return err
}

// WriteText writes normalized UTF-8 LF text to Out and emits a hint to Err if >100 KiB.
func (w *Writer) WriteText(body string) error {
	body = normalizeLF(body)
	if len(body) > LargeOutputThreshold && w.Err != nil {
		_, _ = fmt.Fprintln(w.Err, "hint: output is >100 KB; consider -o FILE")
	}
	_, err := io.WriteString(w.Out, body)
	return err
}

// WriteAtomicFile writes content (normalized to LF) atomically to path with mode
// (output files use private mode 0600), rejecting "-".
func WriteAtomicFile(path, content string, mode os.FileMode) (int, error) {
	if path == "" || path == "-" {
		return 0, NewError(ExitUsage, "invalid_output_path", "output file path '-' is not allowed; omit -o to write to stdout", "")
	}
	content = normalizeLF(content)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, WrapError(ExitError, "write_failed", fmt.Sprintf("create directory %s: %v", dir, err), "", err)
	}
	tmp, err := os.CreateTemp(dir, ".atlctl-out-*")
	if err != nil {
		return 0, WrapError(ExitError, "write_failed", fmt.Sprintf("create temp file in %s: %v", dir, err), "", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return 0, WrapError(ExitError, "write_failed", fmt.Sprintf("chmod temp file: %v", err), "", err)
	}
	n, err := io.WriteString(tmp, content)
	if err != nil {
		_ = tmp.Close()
		return 0, WrapError(ExitError, "write_failed", fmt.Sprintf("write %s: %v", path, err), "", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, WrapError(ExitError, "write_failed", fmt.Sprintf("close %s: %v", path, err), "", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return 0, WrapError(ExitError, "write_failed", fmt.Sprintf("rename %s: %v", path, err), "", err)
	}
	cleanup = false
	return n, nil
}

// WriteToFile writes content atomically to path as a private file (mode 0600) and reports the summary to Out.
func (w *Writer) WriteToFile(path, content, profile, instance string) error {
	n, err := WriteAtomicFile(path, content, 0o600)
	if err != nil {
		return err
	}
	if w.JSON {
		return w.WriteJSON(profile, instance, map[string]any{"written": path, "bytes": n})
	}
	_, err = fmt.Fprintf(w.Out, "written: %s (%d bytes)\n", path, n)
	return err
}

// WriteError writes an error to Err (JSON or plain text). Preview errors do not print an error banner.
func (w *Writer) WriteError(err error) {
	if err == nil || w.Err == nil {
		return
	}
	var ce *CLIError
	var payload errorPayload
	if errors.As(err, &ce) {
		if ce.ExitCode == ExitPreview {
			return
		}
		code := ce.Code
		if code == "" {
			code = defaultErrorCode(ce.ExitCode)
		}
		payload = errorPayload{
			Code:     code,
			ExitCode: ce.ExitCode,
			Message:  ce.Message,
			Hint:     ce.Hint,
			Details:  ce.Details,
		}
	} else {
		payload = errorPayload{
			Code:     "error",
			ExitCode: ExitError,
			Message:  err.Error(),
		}
	}
	if w.JSON {
		enc := json.NewEncoder(w.Err)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(errorEnvelope{
			SchemaVersion: SchemaVersion,
			Error:         payload,
		})
		return
	}
	_, _ = fmt.Fprintf(w.Err, "error: %s\n", payload.Message)
	if payload.Hint != "" {
		_, _ = fmt.Fprintf(w.Err, "hint: %s\n", payload.Hint)
	}
}

// RenderPreviewText renders a standard human-readable write preview (§9.3).
func RenderPreviewText(profile, displayHost, operation, body string, warnings []string) string {
	var b strings.Builder
	b.WriteString(FormatHeader(profile, displayHost))
	b.WriteByte('\n')
	b.WriteString("PREVIEW — nothing has been changed. Re-run the same command with --yes to apply.\n")
	b.WriteString("Operation: ")
	b.WriteString(operation)
	b.WriteByte('\n')
	if body != "" {
		b.WriteString(normalizeLF(body))
		if !strings.HasSuffix(body, "\n") {
			b.WriteByte('\n')
		}
	}
	if len(warnings) > 0 {
		b.WriteString("Warnings:\n")
		for _, warn := range warnings {
			b.WriteString("  ")
			b.WriteString(warn)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
