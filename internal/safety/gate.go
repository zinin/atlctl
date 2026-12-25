package safety

import (
	"fmt"
	"strings"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/version"
)

// WriteResult is the structured JSON payload for executed write commands (§9.4).
type WriteResult struct {
	Operation string `json:"operation"`
	Target    any    `json:"target,omitempty"`
	Result    any    `json:"result,omitempty"`
	Journal   bool   `json:"journal"`
}

// WriteRequest describes a guarded server mutation (§10.1–§10.5).
type WriteRequest struct {
	Profile       string
	InstanceURL   string
	Command       string
	Target        string
	Instance      config.Instance
	Yes           bool
	Preview       output.PreviewData
	RenderPreview func() string
	Execute       func() (result any, details map[string]any, renderResult func() string, err error)
	CWD           string
	Writer        *output.Writer
	Journal       *Journal
}

// CheckReadOnly rejects writes to read_only instances with ExitPermission (5) before preview (§10.2).
func CheckReadOnly(inst config.Instance, instanceURL string) error {
	if !inst.ReadOnly {
		return nil
	}
	return output.NewError(
		output.ExitPermission,
		"read_only",
		fmt.Sprintf("instance %s is configured as read_only", instanceURL),
		"remove read_only from config or target a writable profile",
	)
}

// CheckOwner verifies that an object belongs to the authenticated user (§10.3).
// Matches case-insensitively on username or user key; rejects when neither matches or both are empty.
func CheckOwner(kind, objectID, ownerUsername, ownerKey, currentUsername, currentKey string) error {
	return CheckOwnerAction("delete", kind, objectID, ownerUsername, ownerKey, currentUsername, currentKey)
}

// CheckOwnerAction verifies that an object belongs to the authenticated user for the given action (§10.3).
// Matches case-insensitively on username or user key; rejects when neither matches or both are empty.
func CheckOwnerAction(action, kind, objectID, ownerUsername, ownerKey, currentUsername, currentKey string) error {
	oUser := strings.TrimSpace(ownerUsername)
	oKey := strings.TrimSpace(ownerKey)
	cUser := strings.TrimSpace(currentUsername)
	cKey := strings.TrimSpace(currentKey)

	if (oUser != "" && cUser != "" && strings.EqualFold(oUser, cUser)) ||
		(oKey != "" && cKey != "" && strings.EqualFold(oKey, cKey)) {
		return nil
	}

	verb := strings.TrimSpace(action)
	if verb == "" {
		verb = "delete"
	}
	past := "deleted"
	if verb == "edit" {
		past = "edited"
	}

	ownerDisp := oUser
	if ownerDisp == "" {
		ownerDisp = oKey
	}
	if ownerDisp == "" {
		ownerDisp = "unknown"
	}
	currDisp := cUser
	if currDisp == "" {
		currDisp = cKey
	}
	if currDisp == "" {
		currDisp = "unknown"
	}
	return output.NewError(
		output.ExitPermission,
		"not_owner",
		fmt.Sprintf("cannot %s %s %s: owned by %s, current user is %s", verb, kind, objectID, ownerDisp, currDisp),
		fmt.Sprintf("only your own items can be %s via atlctl; use the web UI for others", past),
	)
}

// CheckVersion verifies optimistic-concurrency page versions (§10.4).
func CheckVersion(expected, actual int, by, when string) error {
	if expected == actual {
		return nil
	}
	if strings.TrimSpace(by) == "" {
		by = "unknown"
	}
	if strings.TrimSpace(when) == "" {
		when = "unknown"
	}
	return output.NewError(
		output.ExitConflict,
		"version_conflict",
		fmt.Sprintf("page changed since version %d (now %d by %s at %s); re-read and re-apply the edit", expected, actual, by, when),
		"",
	)
}

// ExecuteWrite enforces the read_only check, preview/--yes gate, audit journaling, and output rendering.
func ExecuteWrite(req WriteRequest) error {
	if err := CheckReadOnly(req.Instance, req.InstanceURL); err != nil {
		return err
	}

	op := req.Preview.Operation
	if op == "" {
		op = req.Command
	}

	if !req.Yes {
		if req.Writer != nil {
			if req.Writer.JSON {
				pd := req.Preview
				pd.Preview = true
				pd.Operation = op
				if pd.Warnings == nil {
					pd.Warnings = []string{}
				}
				if err := req.Writer.WriteJSON(req.Profile, req.InstanceURL, pd); err != nil {
					return err
				}
			} else {
				var text string
				if req.RenderPreview != nil {
					text = req.RenderPreview()
				} else {
					text = output.RenderPreviewText(req.Profile, config.DisplayHost(req.InstanceURL), op, "", req.Preview.Warnings)
				}
				if err := req.Writer.WriteText(text); err != nil {
					return err
				}
			}
		}
		return output.NewError(output.ExitPreview, "preview", "preview only; re-run with --yes to apply", "")
	}

	res, details, renderResult, execErr := req.Execute()

	journalOK := false
	if req.Journal != nil {
		if req.Journal.PathErr != nil || req.Journal.Path == "" {
			if req.Writer != nil && req.Writer.Err != nil {
				msg := "journal path is not set"
				if req.Journal.PathErr != nil {
					msg = req.Journal.PathErr.Error()
				}
				_, _ = fmt.Fprintf(req.Writer.Err, "warning: failed to write journal: %s\n", msg)
			}
		} else {
			entry := JournalEntry{
				AtlctlVersion: version.Current().Version,
				Profile:       req.Profile,
				Instance:      req.InstanceURL,
				Command:       req.Command,
				Target:        req.Target,
				Result:        "ok",
				ExitCode:      output.ExitOK,
				Details:       details,
				CWD:           req.CWD,
			}
			if execErr != nil {
				entry.Result = "error"
				entry.ExitCode = output.ExitCodeOf(execErr)
			}
			if jerr := req.Journal.Append(entry); jerr != nil {
				if req.Writer != nil && req.Writer.Err != nil {
					_, _ = fmt.Fprintf(req.Writer.Err, "warning: failed to write journal: %v\n", jerr)
				}
			} else {
				journalOK = true
			}
		}
	}

	// Render output on success or partial failure (code 8 prints its result table before returning error).
	if execErr == nil || output.ExitCodeOf(execErr) == output.ExitPartial {
		if req.Writer != nil {
			if req.Writer.JSON {
				target := req.Preview.Target
				if target == nil && req.Target != "" {
					target = req.Target
				}
				if werr := req.Writer.WriteJSON(req.Profile, req.InstanceURL, WriteResult{
					Operation: op,
					Target:    target,
					Result:    res,
					Journal:   journalOK,
				}); werr != nil && execErr == nil {
					return werr
				}
			} else if renderResult != nil {
				if werr := req.Writer.WriteText(renderResult()); werr != nil && execErr == nil {
					return werr
				}
			}
		}
	}

	return execErr
}
