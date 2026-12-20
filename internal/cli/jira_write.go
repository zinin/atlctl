package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/attach"
	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
	"github.com/zinin/atlctl/internal/safety"
)

const maxTextInputBytes = 20 * 1024 * 1024

var safeJiraFilenameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (a *app) journal() *safety.Journal {
	p, err := config.DefaultJournalPath(a.rt.LookupEnv)
	return &safety.Journal{Path: p, PathErr: err}
}

func (a *app) resolveJiraPair(ctx context.Context, rawFrom, rawTo string) (profile.Resolved, *jira.Client, profile.JiraTarget, profile.JiraTarget, error) {
	fromTarget, err := profile.ParseJiraTarget(rawFrom)
	if err != nil {
		return profile.Resolved{}, nil, fromTarget, profile.JiraTarget{}, err
	}
	toTarget, err := profile.ParseJiraTarget(rawTo)
	if err != nil {
		return profile.Resolved{}, nil, fromTarget, toTarget, err
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return profile.Resolved{}, nil, fromTarget, toTarget, err
	}
	res, err := a.newResolver(cfg).ResolvePair(ctx,
		profile.ResolveRequest{
			Product:         profile.ProductJira,
			ExplicitProfile: a.effectiveProfile(),
			TargetURL:       fromTarget.RawURL,
			ProjectKey:      fromTarget.ProjectKey,
			CWD:             a.cwd(),
		},
		profile.ResolveRequest{
			Product:         profile.ProductJira,
			ExplicitProfile: a.effectiveProfile(),
			TargetURL:       toTarget.RawURL,
			ProjectKey:      toTarget.ProjectKey,
			CWD:             a.cwd(),
		},
	)
	if err != nil {
		return profile.Resolved{}, nil, fromTarget, toTarget, err
	}
	a.logDebugResolved(res)
	if err := profile.RequireToken(res); err != nil {
		return profile.Resolved{}, nil, fromTarget, toTarget, err
	}
	hc, err := a.newHTTPClient(res.InstanceURL, res.Instance)
	if err != nil {
		return profile.Resolved{}, nil, fromTarget, toTarget, err
	}
	return res, jira.New(hc), fromTarget, toTarget, nil
}

func readBoundedInput(filePath string, in io.Reader, label string) (string, error) {
	if filePath == "-" {
		if in == nil {
			in = os.Stdin
		}
		b, err := io.ReadAll(io.LimitReader(in, maxTextInputBytes+1))
		if err != nil {
			return "", output.WrapError(output.ExitError, "stdin_read_error", fmt.Sprintf("read stdin: %v", err), "", err)
		}
		if len(b) > maxTextInputBytes {
			name := label
			if name == "" {
				name = "stdin"
			}
			return "", output.NewError(output.ExitUsage, "input_too_large",
				fmt.Sprintf("%s exceeds %d byte limit", name, maxTextInputBytes), "")
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n"), nil
	}
	f, err := os.Open(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", output.WrapError(output.ExitUsage, "file_not_found", fmt.Sprintf("file not found: %s", filePath), "", err)
		}
		return "", output.WrapError(output.ExitError, "file_read_error", fmt.Sprintf("read %s: %v", filePath, err), "", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxTextInputBytes+1))
	if err != nil {
		return "", output.WrapError(output.ExitError, "file_read_error", fmt.Sprintf("read %s: %v", filePath, err), "", err)
	}
	if len(b) > maxTextInputBytes {
		return "", output.NewError(output.ExitUsage, "input_too_large",
			fmt.Sprintf("%s exceeds %d byte limit", filePath, maxTextInputBytes), "")
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n"), nil
}

func readTextInput(inline string, inlineSet bool, filePath string, required bool, label string, in io.Reader) (string, bool, error) {
	hasFile := strings.TrimSpace(filePath) != ""
	if inlineSet && hasFile {
		return "", false, output.NewError(output.ExitUsage, "conflicting_flags",
			fmt.Sprintf("--%s and --%s-file are mutually exclusive", label, label), "")
	}
	if !inlineSet && !hasFile {
		if required {
			return "", false, output.NewError(output.ExitUsage, "missing_input",
				fmt.Sprintf("one of --%s or --%s-file is required", label, label), "")
		}
		return "", false, nil
	}
	if inlineSet {
		return strings.ReplaceAll(inline, "\r\n", "\n"), true, nil
	}
	s, err := readBoundedInput(filePath, in, fmt.Sprintf("--%s-file input", label))
	if err != nil {
		return "", false, err
	}
	return s, true, nil
}

func isEmptyFieldValue(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		return rv.Len() == 0
	}
	return false
}

func readFieldsJSON(path string, in io.Reader) (map[string]any, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, _, err := readTextInput("", false, path, true, "fields-json", in)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		return nil, output.WrapError(output.ExitUsage, "invalid_fields_json",
			fmt.Sprintf("--fields-json must be a valid JSON object: %v", err), "", err)
	}
	return m, nil
}

type fieldAssign struct {
	key string
	val string
}

func parseFieldAssignments(raw []string) ([]fieldAssign, error) {
	out := make([]fieldAssign, 0, len(raw))
	for _, s := range raw {
		k, v, ok := strings.Cut(s, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, output.NewError(output.ExitUsage, "invalid_field_flag",
				fmt.Sprintf("invalid --field %q (expected NAME_OR_ID=VALUE)", s), "")
		}
		out = append(out, fieldAssign{key: k, val: v})
	}
	return out, nil
}

func formatQuotedBody(label, body string) string {
	norm := strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(strings.TrimSuffix(norm, "\n"), "\n")
	if norm == "" {
		lines = []string{""}
	}
	unit := "lines"
	if len(lines) == 1 {
		unit = "line"
	}
	var b strings.Builder
	if strings.HasSuffix(label, ")") {
		fmt.Fprintf(&b, "%s, %d %s):\n", strings.TrimSuffix(label, ")"), len(lines), unit)
	} else {
		fmt.Fprintf(&b, "%s (%d %s):\n", label, len(lines), unit)
	}
	for _, line := range lines {
		b.WriteString("| ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func formatPreviewValue(v any) string {
	if v == nil {
		return "null"
	}
	switch x := v.(type) {
	case string:
		return x
	case []string:
		return strings.Join(x, ", ")
	case map[string]string:
		if val, ok := x["value"]; ok {
			return val
		}
		if name, ok := x["name"]; ok {
			return name
		}
		if key, ok := x["key"]; ok {
			return key
		}
	case []map[string]string:
		parts := make([]string, 0, len(x))
		for _, m := range x {
			parts = append(parts, formatPreviewValue(m))
		}
		return strings.Join(parts, ", ")
	}
	if s := jira.FormatFieldValue(v); s != "" {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func newJiraCommentAddCmd(a *app) *cobra.Command {
	var bodyFlag, bodyFileFlag, visFlag string
	cmd := &cobra.Command{
		Use:     "add TARGET",
		Short:   "Add a Jira wiki-markup comment to an issue (preview unless --yes)",
		Long:    "Add a comment to TARGET using Jira wiki markup via --body or --body-file ('-' for stdin). Without --yes, prints a preview with Markdown trap warnings and exits with code 10.",
		Example: "  atlctl jira comment add PROJ-123 --body 'Reproduced on develop.'\n  atlctl jira comment add PROJ-123 --body-file note.wiki --visibility role:Developers --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, _, err := readTextInput(bodyFlag, cmd.Flags().Changed("body"), bodyFileFlag, true, "body", a.rt.In)
			if err != nil {
				return err
			}
			vis, err := jira.ParseVisibility(visFlag)
			if err != nil {
				return err
			}
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			issue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{CommentLimit: 0})
			if err != nil {
				return err
			}
			warnings := safety.CheckJiraWikiWarnings(body)
			op := fmt.Sprintf("add comment to %s (%s)", target.Key, issue.Summary)

			var previewBody strings.Builder
			if vis != nil {
				fmt.Fprintf(&previewBody, "Visibility: %s:%s\n", vis.Type, vis.Value)
			}
			previewBody.WriteString(formatQuotedBody("Body (Jira wiki markup)", body))

			changes := map[string]any{
				"body":       body,
				"body_lines": len(strings.Split(strings.TrimSuffix(body, "\n"), "\n")),
			}
			if vis != nil {
				changes["visibility"] = fmt.Sprintf("%s:%s", vis.Type, vis.Value)
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira comment add",
				Target:      target.Key,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    map[string]any{"issue": target.Key, "summary": issue.Summary},
					Changes:   changes,
					Warnings:  warnings,
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), warnings)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					cm, err := jc.AddComment(cmd.Context(), target.Key, body, vis)
					if err != nil {
						return nil, nil, nil, err
					}
					commentURL := fmt.Sprintf("%s/browse/%s?focusedCommentId=%s", res.InstanceURL, target.Key, cm.ID)
					result := map[string]any{"id": cm.ID, "issue": target.Key, "url": commentURL}
					details := map[string]any{"comment_id": cm.ID}
					if vis != nil {
						details["visibility"] = fmt.Sprintf("%s:%s", vis.Type, vis.Value)
					}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Added comment %s to %s\n", cm.ID, target.Key)
						fmt.Fprintf(&b, "URL: %s\n", commentURL)
						fmt.Fprintf(&b, "Hint: check rendering with: atlctl jira comment get %s %s --rendered\n", target.Key, cm.ID)
						return b.String()
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "Comment text (Jira wiki markup)")
	cmd.Flags().StringVar(&bodyFileFlag, "body-file", "", "Read comment text from FILE ('-' for stdin)")
	cmd.Flags().StringVar(&visFlag, "visibility", "", "Restrict comment visibility (role:NAME or group:NAME)")
	return cmd
}

func newJiraCommentEditCmd(a *app) *cobra.Command {
	var bodyFlag, bodyFileFlag string
	cmd := &cobra.Command{
		Use:     "edit TARGET COMMENT_ID",
		Short:   "Edit an existing Jira comment (preview diff unless --yes)",
		Long:    "Replace the body of COMMENT_ID on TARGET via --body or --body-file ('-' for stdin). Without --yes, prints a unified diff and Markdown trap warnings and exits with code 10. Identical text (ignoring a final newline) is reported as \"No changes\" with exit code 0 and nothing is sent.",
		Example: "  atlctl jira comment edit PROJ-123 20001 --body-file updated.wiki\n  atlctl jira comment edit PROJ-123 20001 --body 'Updated note.' --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			commentID := strings.TrimSpace(args[1])
			if commentID == "" {
				return output.NewError(output.ExitUsage, "invalid_comment_id", "comment ID must not be empty", "")
			}
			newBody, _, err := readTextInput(bodyFlag, cmd.Flags().Changed("body"), bodyFileFlag, true, "body", a.rt.In)
			if err != nil {
				return err
			}
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			issue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{CommentLimit: 0})
			if err != nil {
				return err
			}
			existing, err := jc.GetComment(cmd.Context(), target.Key, commentID, false)
			if err != nil {
				return err
			}
			diffText, added, removed, _ := safety.UnifiedDiff("current", "new", existing.Body, newBody, safety.DefaultDiffMaxLines)
			op := fmt.Sprintf("edit comment %s on %s (%s)", commentID, target.Key, issue.Summary)
			previewTarget := map[string]any{"issue": target.Key, "summary": issue.Summary, "comment_id": commentID}
			if added == 0 && removed == 0 {
				w := a.writer()
				if w.JSON {
					return w.WriteJSON(res.ProfileName, res.InstanceURL, safety.WriteResult{
						Operation: op,
						Target:    previewTarget,
						Result:    map[string]any{"changed": false, "id": commentID, "issue": target.Key},
						Journal:   false,
					})
				}
				return w.WriteText(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
					fmt.Sprintf("No changes: comment %s on %s already has this text\n", commentID, target.Key))
			}
			warnings := safety.CheckJiraWikiWarnings(newBody)

			var previewBody strings.Builder
			if existing.Visibility != nil {
				fmt.Fprintf(&previewBody, "Visibility: %s:%s (kept)\n", existing.Visibility.Type, existing.Visibility.Value)
			}
			previewBody.WriteString(diffText)

			changes := map[string]any{"added_lines": added, "removed_lines": removed, "diff": diffText}
			if existing.Visibility != nil {
				changes["visibility"] = fmt.Sprintf("%s:%s", existing.Visibility.Type, existing.Visibility.Value)
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira comment edit",
				Target:      target.Key + "/" + commentID,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    previewTarget,
					Changes:   changes,
					Warnings:  warnings,
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), warnings)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					cm, err := jc.EditComment(cmd.Context(), target.Key, commentID, newBody, existing.Visibility)
					if err != nil {
						return nil, nil, nil, err
					}
					commentURL := fmt.Sprintf("%s/browse/%s?focusedCommentId=%s", res.InstanceURL, target.Key, cm.ID)
					result := map[string]any{"id": cm.ID, "issue": target.Key, "url": commentURL}
					details := map[string]any{"comment_id": cm.ID}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Updated comment %s on %s\n", cm.ID, target.Key)
						fmt.Fprintf(&b, "URL: %s\n", commentURL)
						fmt.Fprintf(&b, "Hint: check rendering with: atlctl jira comment get %s %s --rendered\n", target.Key, cm.ID)
						return b.String()
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "New comment text (Jira wiki markup)")
	cmd.Flags().StringVar(&bodyFileFlag, "body-file", "", "Read new comment text from FILE ('-' for stdin)")
	return cmd
}

func newJiraCommentDeleteCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "delete TARGET COMMENT_ID",
		Short:   "Delete your own Jira comment (preview unless --yes)",
		Long:    "Delete COMMENT_ID on TARGET. Enforces ownership: only comments authored by the authenticated user can be deleted (exit 5 otherwise).",
		Example: "  atlctl jira comment delete PROJ-123 20001\n  atlctl jira comment delete PROJ-123 20001 --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			commentID := strings.TrimSpace(args[1])
			if commentID == "" {
				return output.NewError(output.ExitUsage, "invalid_comment_id", "comment ID must not be empty", "")
			}
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			issue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{CommentLimit: 0})
			if err != nil {
				return err
			}
			existing, err := jc.GetComment(cmd.Context(), target.Key, commentID, false)
			if err != nil {
				return err
			}
			me, err := jc.Myself(cmd.Context())
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			var authorUser, authorKey string
			if existing.Author != nil {
				authorUser = existing.Author.Username
				authorKey = existing.Author.Key
			}
			if err := safety.CheckOwner("comment", commentID, authorUser, authorKey, me.Username, me.Key); err != nil {
				return err
			}

			op := fmt.Sprintf("delete comment %s on %s (%s)", commentID, target.Key, issue.Summary)
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "ID: %s | Author: %s | Created: %s\n",
				existing.ID, formatJiraUser(existing.Author), output.FormatTime(existing.Created))
			previewBody.WriteString(formatQuotedBody("Body", existing.Body))

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira comment delete",
				Target:      target.Key + "/" + commentID,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    map[string]any{"issue": target.Key, "summary": issue.Summary, "comment_id": commentID, "author": authorUser, "created": existing.Created},
					Changes:   map[string]any{"body": existing.Body},
					Warnings:  []string{},
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					if err := jc.DeleteComment(cmd.Context(), target.Key, commentID); err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"deleted": true, "issue": target.Key, "comment_id": commentID}
					details := map[string]any{"comment_id": commentID}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Deleted comment %s from %s\n", commentID, target.Key)
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
}

func newJiraIssueCreateCmd(a *app) *cobra.Command {
	var projectFlag, typeFlag, summaryFlag string
	var descFlag, descFileFlag, fieldsJSONFlag string
	var parentFlag, assigneeFlag, labelsFlag, componentsFlag, priorityFlag string
	var fieldFlags []string

	cmd := &cobra.Command{
		Use:     "create",
		Short:   "Create a new Jira issue (preview unless --yes)",
		Long:    "Create a Jira issue validated against project createmeta. Coerces --field NAME_OR_ID=VALUE according to field schema and merges optional --fields-json. Checks required fields before preview or write.",
		Example: "  atlctl jira issue create --project PROJ --type Bug --summary 'Fix upload' --priority Major\n  atlctl jira issue create --project PROJ --type Task --summary 'Setup' --field 'Epic Link=PROJ-10' --yes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projectKey := strings.ToUpper(strings.TrimSpace(projectFlag))
			if projectKey == "" || strings.TrimSpace(typeFlag) == "" || strings.TrimSpace(summaryFlag) == "" {
				return output.NewError(output.ExitUsage, "missing_required_flags",
					"--project, --type, and --summary are required", "")
			}
			if descFileFlag == "-" && fieldsJSONFlag == "-" {
				return output.NewError(output.ExitUsage, "conflicting_stdin",
					"only one input can be read from stdin ('-')", "")
			}
			desc, hasDesc, err := readTextInput(descFlag, cmd.Flags().Changed("description"), descFileFlag, false, "description", a.rt.In)
			if err != nil {
				return err
			}
			extraJSON, err := readFieldsJSON(fieldsJSONFlag, a.rt.In)
			if err != nil {
				return err
			}
			if _, hasProj := extraJSON["project"]; hasProj {
				return output.NewError(output.ExitUsage, "conflicting_fields",
					"project and issue type are set only by --project and --type", "")
			}
			if _, hasType := extraJSON["issuetype"]; hasType {
				return output.NewError(output.ExitUsage, "conflicting_fields",
					"project and issue type are set only by --project and --type", "")
			}
			assigns, err := parseFieldAssignments(fieldFlags)
			if err != nil {
				return err
			}
			for _, fa := range assigns {
				if strings.EqualFold(fa.key, "project") || strings.EqualFold(fa.key, "issuetype") {
					return output.NewError(output.ExitUsage, "conflicting_fields",
						"project and issue type are set only by --project and --type", "")
				}
			}
			var parentKey string
			if strings.TrimSpace(parentFlag) != "" {
				pt, err := profile.ParseJiraTarget(parentFlag)
				if err != nil {
					return err
				}
				if pt.RawURL != "" {
					return output.NewError(output.ExitUsage, "invalid_parent",
						fmt.Sprintf("--parent takes an issue key, not a URL: %s", parentFlag),
						fmt.Sprintf("pass --parent %s if that issue is in the same Jira instance as project %s", pt.Key, projectKey))
				}
				parentKey = pt.Key
			}

			res, jc, _, err := a.resolveJira(cmd.Context(), "", projectKey)
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			it, err := jc.ResolveIssueType(cmd.Context(), projectKey, typeFlag)
			if err != nil {
				return withHint(err, fmt.Sprintf("run 'atlctl jira project meta %s' to list issue types", projectKey), "unknown_issue_type")
			}
			metaFields, err := jc.CreateMetaFields(cmd.Context(), projectKey, it.ID)
			if err != nil {
				return err
			}
			metaByID := make(map[string]jira.FieldMeta, len(metaFields))
			for _, fm := range metaFields {
				metaByID[fm.ID] = fm
			}

			fields := map[string]any{
				"project":   map[string]string{"key": projectKey},
				"issuetype": map[string]string{"id": it.ID},
				"summary":   summaryFlag,
			}
			if hasDesc {
				fields["description"] = desc
			}
			if parentKey != "" {
				fields["parent"] = map[string]string{"key": parentKey}
			}
			if strings.TrimSpace(assigneeFlag) != "" {
				fields["assignee"] = map[string]string{"name": strings.TrimSpace(assigneeFlag)}
			}
			if strings.TrimSpace(labelsFlag) != "" {
				fields["labels"] = splitCSV(labelsFlag)
			}
			if strings.TrimSpace(componentsFlag) != "" {
				if fm, ok := metaByID["components"]; ok {
					val, err := jira.CoerceFieldValue(fm, componentsFlag)
					if err != nil {
						return err
					}
					fields["components"] = val
				} else {
					comps := splitCSV(componentsFlag)
					arr := make([]map[string]string, 0, len(comps))
					for _, c := range comps {
						arr = append(arr, map[string]string{"name": c})
					}
					fields["components"] = arr
				}
			}
			if strings.TrimSpace(priorityFlag) != "" {
				if fm, ok := metaByID["priority"]; ok {
					val, err := jira.CoerceFieldValue(fm, priorityFlag)
					if err != nil {
						return err
					}
					fields["priority"] = val
				} else {
					fields["priority"] = map[string]string{"name": strings.TrimSpace(priorityFlag)}
				}
			}

			for _, fa := range assigns {
				fm, err := jira.MatchFieldMeta(metaFields, fa.key)
				if err != nil {
					return withHint(err,
						fmt.Sprintf("use 'atlctl jira project meta %s --type %q' or 'atlctl jira field search' to find exact field names or IDs", projectKey, it.Name),
						"unknown_field")
				}
				if fm.ID == "project" || fm.ID == "issuetype" {
					return output.NewError(output.ExitUsage, "conflicting_fields",
						"project and issue type are set only by --project and --type", "")
				}
				val, err := jira.CoerceFieldValue(*fm, fa.val)
				if err != nil {
					return err
				}
				fields[fm.ID] = val
			}
			for k, v := range extraJSON {
				fields[k] = v
			}

			// Validate required fields from createmeta (§11.4).
			var missing []string
			for _, fm := range metaFields {
				if !fm.Required || fm.HasDefaultValue {
					continue
				}
				if val, ok := fields[fm.ID]; !ok || isEmptyFieldValue(val) {
					missing = append(missing, fmt.Sprintf("%s (%s)", fm.Name, fm.ID))
				}
			}
			if len(missing) > 0 {
				return output.NewError(output.ExitUsage, "missing_required_fields",
					fmt.Sprintf("missing required fields for %s/%s: %s", projectKey, it.Name, strings.Join(missing, ", ")),
					fmt.Sprintf("inspect fields with: atlctl jira project meta %s --type %q", projectKey, it.Name))
			}

			var warnings []string
			if descStr, ok := fields["description"].(string); ok {
				warnings = safety.CheckJiraWikiWarnings(descStr)
			}

			op := fmt.Sprintf("create %s in %s", it.Name, projectKey)
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "Project: %s | Type: %s\n", projectKey, it.Name)
			fmt.Fprintf(&previewBody, "Summary: %s\n", formatPreviewValue(fields["summary"]))
			fieldKeys := make([]string, 0, len(fields))
			for k := range fields {
				if k == "project" || k == "issuetype" || k == "summary" || k == "description" {
					continue
				}
				fieldKeys = append(fieldKeys, k)
			}
			slices.Sort(fieldKeys)
			for _, k := range fieldKeys {
				label := k
				if fm, ok := metaByID[k]; ok && fm.Name != "" {
					label = fmt.Sprintf("%s (%s)", fm.Name, k)
				}
				fmt.Fprintf(&previewBody, "  %s: %s\n", label, formatPreviewValue(fields[k]))
			}
			if descVal, ok := fields["description"]; ok {
				if s, isStr := descVal.(string); isStr {
					previewBody.WriteString(formatQuotedBody("Description (Jira wiki markup)", s))
				} else {
					fmt.Fprintf(&previewBody, "  Description (description): %s\n", formatPreviewValue(descVal))
				}
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira issue create",
				Target:      projectKey,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    map[string]any{"project": projectKey, "type": it.Name},
					Changes:   map[string]any{"fields": fields},
					Warnings:  warnings,
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), warnings)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					key, id, err := jc.CreateIssue(cmd.Context(), fields)
					if err != nil {
						return nil, nil, nil, err
					}
					issueURL := fmt.Sprintf("%s/browse/%s", res.InstanceURL, key)
					result := map[string]any{"key": key, "id": id, "url": issueURL}
					details := map[string]any{"key": key, "id": id, "project": projectKey, "type": it.Name}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Created %s (id %s)\n", key, id)
						fmt.Fprintf(&b, "URL: %s\n", issueURL)
						return b.String()
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "Project key (required)")
	cmd.Flags().StringVar(&typeFlag, "type", "", "Issue type name or ID (required)")
	cmd.Flags().StringVar(&summaryFlag, "summary", "", "Issue summary (required)")
	cmd.Flags().StringVar(&descFlag, "description", "", "Issue description (Jira wiki markup)")
	cmd.Flags().StringVar(&descFileFlag, "description-file", "", "Read issue description from FILE ('-' for stdin)")
	cmd.Flags().StringArrayVar(&fieldFlags, "field", nil, "Additional field assignment NAME_OR_ID=VALUE (repeatable)")
	cmd.Flags().StringVar(&fieldsJSONFlag, "fields-json", "", "JSON object file merged into fields ('-' for stdin) (keys are field IDs)")
	cmd.Flags().StringVar(&parentFlag, "parent", "", "Parent issue key (for subtasks)")
	cmd.Flags().StringVar(&assigneeFlag, "assignee", "", "Assignee username")
	cmd.Flags().StringVar(&labelsFlag, "labels", "", "Comma-separated labels")
	cmd.Flags().StringVar(&componentsFlag, "components", "", "Comma-separated component names")
	cmd.Flags().StringVar(&priorityFlag, "priority", "", "Priority name")
	return cmd
}

func currentIssueFieldDisplay(issue *jira.Issue, fm jira.FieldMeta) string {
	switch fm.ID {
	case "summary":
		return issue.Summary
	case "description":
		return issue.Description
	case "priority":
		return issue.Priority
	case "assignee":
		return formatJiraUser(issue.Assignee)
	case "reporter":
		return formatJiraUser(issue.Reporter)
	case "resolution":
		if issue.Resolution != nil {
			return *issue.Resolution
		}
		return ""
	case "issuetype":
		return issue.Type
	case "parent":
		if issue.Parent != nil {
			return issue.Parent.Key
		}
		return ""
	case "labels":
		return strings.Join(issue.Labels, ", ")
	case "components":
		return strings.Join(issue.Components, ", ")
	case "fixVersions":
		return strings.Join(issue.FixVersions, ", ")
	case "versions":
		return strings.Join(issue.AffectsVersions, ", ")
	case "duedate":
		if issue.Due != nil {
			return *issue.Due
		}
		return ""
	case "environment":
		return issue.Environment
	default:
		if v, ok := issue.CustomFields[fm.Name]; ok {
			return v
		}
		if v, ok := issue.CustomFields[fmt.Sprintf("%s (%s)", fm.Name, fm.ID)]; ok {
			return v
		}
		return ""
	}
}

func newJiraIssueUpdateCmd(a *app) *cobra.Command {
	var summaryFlag, descFlag, descFileFlag, fieldsJSONFlag string
	var fieldFlags, addLabels, removeLabels []string

	cmd := &cobra.Command{
		Use:     "update TARGET",
		Short:   "Update fields or labels on a Jira issue (preview unless --yes)",
		Long:    "Update an existing Jira issue validated against /editmeta. Rejects non-editable fields before sending any mutation. Without --yes, shows before -> after preview and exits with code 10.",
		Example: "  atlctl jira issue update PROJ-123 --summary 'New summary' --add-label backend\n  atlctl jira issue update PROJ-123 --field 'Environment Type=Production' --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			hasSummary := cmd.Flags().Changed("summary")
			if descFileFlag == "-" && fieldsJSONFlag == "-" {
				return output.NewError(output.ExitUsage, "conflicting_stdin",
					"only one input can be read from stdin ('-')", "")
			}
			desc, hasDesc, err := readTextInput(descFlag, cmd.Flags().Changed("description"), descFileFlag, false, "description", a.rt.In)
			if err != nil {
				return err
			}
			extraJSON, err := readFieldsJSON(fieldsJSONFlag, a.rt.In)
			if err != nil {
				return err
			}
			assigns, err := parseFieldAssignments(fieldFlags)
			if err != nil {
				return err
			}
			cleanAddLabels := make([]string, 0, len(addLabels))
			for _, l := range addLabels {
				trimmed := strings.TrimSpace(l)
				if trimmed == "" {
					return output.NewError(output.ExitUsage, "invalid_label", "label must not be empty", "")
				}
				cleanAddLabels = append(cleanAddLabels, trimmed)
			}
			cleanRemoveLabels := make([]string, 0, len(removeLabels))
			for _, l := range removeLabels {
				trimmed := strings.TrimSpace(l)
				if trimmed == "" {
					return output.NewError(output.ExitUsage, "invalid_label", "label must not be empty", "")
				}
				cleanRemoveLabels = append(cleanRemoveLabels, trimmed)
			}
			if !hasSummary && !hasDesc && len(assigns) == 0 && len(cleanAddLabels) == 0 && len(cleanRemoveLabels) == 0 && len(extraJSON) == 0 {
				return output.NewError(output.ExitUsage, "no_changes",
					"specify at least one field or label change to apply", "")
			}

			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			editMeta, err := jc.GetEditMeta(cmd.Context(), target.Key)
			if err != nil {
				return err
			}
			editSlice := make([]jira.FieldMeta, 0, len(editMeta))
			for _, fm := range editMeta {
				editSlice = append(editSlice, fm)
			}

			requireEditable := func(fieldID, label string) error {
				if _, ok := editMeta[fieldID]; !ok {
					return output.NewError(output.ExitUsage, "field_not_editable",
						fmt.Sprintf("field %q is not editable on %s", label, target.Key),
						fmt.Sprintf("inspect editable fields via editmeta or check Jira screen for %s", target.Key))
				}
				return nil
			}

			fields := map[string]any{}
			update := map[string]any{}
			if hasSummary {
				if err := requireEditable("summary", "summary"); err != nil {
					return err
				}
				fields["summary"] = summaryFlag
			}
			if hasDesc {
				if err := requireEditable("description", "description"); err != nil {
					return err
				}
				fields["description"] = desc
			}
			for _, fa := range assigns {
				fm, err := jira.MatchFieldMeta(editSlice, fa.key)
				if err != nil {
					if output.ExitCodeOf(err) == output.ExitNotFound {
						return output.NewError(output.ExitUsage, "field_not_editable",
							fmt.Sprintf("field %q is not editable on %s", fa.key, target.Key),
							"field must appear on the issue's Jira edit screen")
					}
					return err
				}
				val, err := jira.CoerceFieldValue(*fm, fa.val)
				if err != nil {
					return err
				}
				fields[fm.ID] = val
			}
			for k, v := range extraJSON {
				if err := requireEditable(k, k); err != nil {
					return err
				}
				fields[k] = v
			}
			if len(cleanAddLabels) > 0 || len(cleanRemoveLabels) > 0 {
				if err := requireEditable("labels", "labels"); err != nil {
					return err
				}
				ops := make([]map[string]string, 0, len(cleanAddLabels)+len(cleanRemoveLabels))
				for _, l := range cleanAddLabels {
					ops = append(ops, map[string]string{"add": l})
				}
				for _, l := range cleanRemoveLabels {
					ops = append(ops, map[string]string{"remove": l})
				}
				update["labels"] = ops
			}
			if _, hasLabelsField := fields["labels"]; hasLabelsField && len(update) > 0 {
				return output.NewError(output.ExitUsage, "conflicting_label_changes",
					"labels cannot be replaced (--field/--fields-json) and edited with --add-label/--remove-label in one update", "")
			}

			curIssue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{CommentLimit: 0, AllFields: true})
			if err != nil {
				return err
			}

			var warnings []string
			if descStr, ok := fields["description"].(string); ok {
				warnings = safety.CheckJiraWikiWarnings(descStr)
			}

			op := fmt.Sprintf("update %s (%s)", target.Key, curIssue.Summary)
			var previewBody strings.Builder
			updatedNames := make([]string, 0, len(fields)+len(update))
			fieldKeys := make([]string, 0, len(fields))
			for k := range fields {
				fieldKeys = append(fieldKeys, k)
			}
			slices.Sort(fieldKeys)
			before := make(map[string]any, len(fields))
			for _, k := range fieldKeys {
				updatedNames = append(updatedNames, k)
				fm := editMeta[k]
				label := k
				if fm.Name != "" && fm.Name != k {
					label = fmt.Sprintf("%s (%s)", fm.Name, k)
				}
				if k == "description" {
					if curIssue.Description == "" {
						before[k] = nil
					} else {
						before[k] = curIssue.Description
					}
					var newDesc string
					switch v := fields[k].(type) {
					case nil:
						newDesc = ""
					case string:
						newDesc = v
					default:
						newDesc = formatPreviewValue(v)
					}
					diffText, _, _, _ := safety.UnifiedDiff("current", "new", curIssue.Description, newDesc, safety.DefaultDiffMaxLines)
					if diffText == "" {
						fmt.Fprintf(&previewBody, "Description: (no changes)\n")
					} else {
						previewBody.WriteString("Description diff:\n")
						previewBody.WriteString(diffText)
					}
					continue
				}
				oldVal := currentIssueFieldDisplay(curIssue, fm)
				if oldVal == "" || (oldVal == "—" && ((k == "assignee" && curIssue.Assignee == nil) || (k == "reporter" && curIssue.Reporter == nil))) {
					before[k] = nil
				} else {
					before[k] = oldVal
				}
				if oldVal == "" {
					oldVal = "—"
				}
				fmt.Fprintf(&previewBody, "  %s: %s -> %s\n", label, oldVal, formatPreviewValue(fields[k]))
			}
			previewChanges := map[string]any{"fields": fields, "update": update, "before": before}
			if len(update) > 0 {
				updatedNames = append(updatedNames, "labels")
				var parts []string
				for _, l := range cleanAddLabels {
					parts = append(parts, "+"+l)
				}
				for _, l := range cleanRemoveLabels {
					parts = append(parts, "-"+l)
				}
				curLbls := "—"
				if len(curIssue.Labels) > 0 {
					curLbls = strings.Join(curIssue.Labels, ", ")
				}
				fmt.Fprintf(&previewBody, "  Labels: [%s] (%s)\n", curLbls, strings.Join(parts, ", "))
				labelsBefore := curIssue.Labels
				if labelsBefore == nil {
					labelsBefore = []string{}
				}
				previewChanges["labels_before"] = labelsBefore
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira issue update",
				Target:      target.Key,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    map[string]any{"issue": target.Key, "summary": curIssue.Summary},
					Changes:   previewChanges,
					Warnings:  warnings,
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), warnings)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					if err := jc.UpdateIssue(cmd.Context(), target.Key, fields, update); err != nil {
						return nil, nil, nil, err
					}
					issueURL := fmt.Sprintf("%s/browse/%s", res.InstanceURL, target.Key)
					result := map[string]any{"key": target.Key, "url": issueURL, "updated_fields": updatedNames}
					details := map[string]any{"key": target.Key, "updated_fields": updatedNames}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Updated %s (%s)\n", target.Key, strings.Join(updatedNames, ", "))
						fmt.Fprintf(&b, "URL: %s\n", issueURL)
						return b.String()
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
	cmd.Flags().StringVar(&summaryFlag, "summary", "", "New issue summary")
	cmd.Flags().StringVar(&descFlag, "description", "", "New issue description (Jira wiki markup)")
	cmd.Flags().StringVar(&descFileFlag, "description-file", "", "Read new description from FILE ('-' for stdin)")
	cmd.Flags().StringArrayVar(&fieldFlags, "field", nil, "Field assignment NAME_OR_ID=VALUE (repeatable)")
	cmd.Flags().StringArrayVar(&addLabels, "add-label", nil, "Add label (repeatable)")
	cmd.Flags().StringArrayVar(&removeLabels, "remove-label", nil, "Remove label (repeatable)")
	cmd.Flags().StringVar(&fieldsJSONFlag, "fields-json", "", "JSON object file merged into fields ('-' for stdin) (keys are field IDs)")
	return cmd
}

func newJiraIssueDeleteCmd(a *app) *cobra.Command {
	var withSubtasks bool
	cmd := &cobra.Command{
		Use:     "delete TARGET",
		Short:   "Delete your own Jira issue (preview unless --yes)",
		Long:    "Delete TARGET. Creator must be the authenticated user, you must hold the delete permission for this issue (checked via /mypermissions?issueKey=...), and issues with subtasks require --with-subtasks with every subtask also created by you (exit 5 otherwise).",
		Example: "  atlctl jira issue delete PROJ-123\n  atlctl jira issue delete PROJ-123 --with-subtasks --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			issue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{CommentLimit: 0})
			if err != nil {
				return err
			}
			me, err := jc.Myself(cmd.Context())
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			var creatorUser, creatorKey string
			if issue.Creator != nil {
				creatorUser = issue.Creator.Username
				creatorKey = issue.Creator.Key
			}
			if err := safety.CheckOwner("issue", target.Key, creatorUser, creatorKey, me.Username, me.Key); err != nil {
				return err
			}
			// Jira DC reports the issue-scoped permission as DELETE_ISSUE, so both keys are requested.
			perms, err := jc.MyIssuePermissions(cmd.Context(), target.Key, "DELETE_ISSUES", "DELETE_ISSUE")
			if err != nil {
				return err
			}
			if !perms["DELETE_ISSUES"] && !perms["DELETE_ISSUE"] {
				return output.NewError(output.ExitPermission, "missing_permission",
					fmt.Sprintf("you do not have DELETE_ISSUES permission on %s", target.Key), "")
			}
			if len(issue.Subtasks) > 0 && !withSubtasks {
				return output.NewError(output.ExitPermission, "issue_has_subtasks",
					fmt.Sprintf("issue %s has %d subtask(s); pass --with-subtasks to delete them too", target.Key, len(issue.Subtasks)), "")
			}

			fetchedSubtasks := make([]*jira.Issue, 0, len(issue.Subtasks))
			if len(issue.Subtasks) > 0 && withSubtasks {
				for _, sub := range issue.Subtasks {
					subIssue, err := jc.GetIssue(cmd.Context(), sub.Key, jira.GetIssueOptions{CommentLimit: 0})
					if err != nil {
						return err
					}
					var subCreatorUser, subCreatorKey string
					if subIssue.Creator != nil {
						subCreatorUser = subIssue.Creator.Username
						subCreatorKey = subIssue.Creator.Key
					}
					if err := safety.CheckOwner("subtask", sub.Key, subCreatorUser, subCreatorKey, me.Username, me.Key); err != nil {
						return err
					}
					if subIssue.Key == "" {
						subIssue.Key = sub.Key
					}
					fetchedSubtasks = append(fetchedSubtasks, subIssue)
				}
			}

			op := fmt.Sprintf("delete issue %s (%s)", target.Key, issue.Summary)
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "Key: %s | Type: %s | Status: %s\n", issue.Key, issue.Type, issue.Status)
			fmt.Fprintf(&previewBody, "Creator: %s | Created: %s\n", formatJiraUser(issue.Creator), output.FormatTime(issue.Created))
			fmt.Fprintf(&previewBody, "Subtasks: %d (deleteSubtasks=%t)\n", len(issue.Subtasks), withSubtasks)
			subtasksToDelete := make([]map[string]any, 0, len(fetchedSubtasks))
			subtaskKeys := make([]string, 0, len(fetchedSubtasks))
			for _, sub := range fetchedSubtasks {
				fmt.Fprintf(&previewBody, "  %s | %s | Creator: %s | Status: %s\n",
					sub.Key, sub.Summary, formatJiraUser(sub.Creator), sub.Status)
				subCreator := ""
				if sub.Creator != nil {
					subCreator = sub.Creator.Username
				}
				subtasksToDelete = append(subtasksToDelete, map[string]any{
					"key":     sub.Key,
					"summary": sub.Summary,
					"creator": subCreator,
					"status":  sub.Status,
				})
				subtaskKeys = append(subtaskKeys, sub.Key)
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira issue delete",
				Target:      target.Key,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    map[string]any{"issue": target.Key, "summary": issue.Summary, "subtasks": len(issue.Subtasks)},
					Changes:   map[string]any{"delete_subtasks": withSubtasks, "subtasks_to_delete": subtasksToDelete},
					Warnings:  []string{},
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					if err := jc.DeleteIssue(cmd.Context(), target.Key, withSubtasks); err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"deleted": true, "key": target.Key, "delete_subtasks": withSubtasks}
					details := map[string]any{"key": target.Key, "delete_subtasks": withSubtasks}
					if len(subtaskKeys) > 0 {
						details["subtasks"] = subtaskKeys
					}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Deleted issue %s\n", target.Key)
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
	cmd.Flags().BoolVar(&withSubtasks, "with-subtasks", false, "Allow deleting issue together with its subtasks")
	return cmd
}

func matchTransition(transitions []jira.Transition, spec string) (*jira.Transition, error) {
	trimmed := strings.TrimSpace(spec)
	for i := range transitions {
		if transitions[i].ID == trimmed {
			t := transitions[i]
			return &t, nil
		}
	}

	ambigErr := func(matches []jira.Transition) error {
		opts := make([]string, 0, len(matches))
		for _, tr := range matches {
			opts = append(opts, fmt.Sprintf("%s: %s -> %s", tr.ID, tr.Name, tr.ToStatus))
		}
		return output.NewError(output.ExitUsage, "ambiguous_transition",
			fmt.Sprintf("transition %q matches multiple transitions: %s", spec, strings.Join(opts, "; ")),
			"specify the exact transition ID or name")
	}

	var nameMatches []jira.Transition
	for _, tr := range transitions {
		if strings.EqualFold(tr.Name, trimmed) {
			nameMatches = append(nameMatches, tr)
		}
	}
	if len(nameMatches) == 1 {
		t := nameMatches[0]
		return &t, nil
	}
	if len(nameMatches) > 1 {
		return nil, ambigErr(nameMatches)
	}

	var statusMatches []jira.Transition
	for _, tr := range transitions {
		if strings.EqualFold(tr.ToStatus, trimmed) {
			statusMatches = append(statusMatches, tr)
		}
	}
	switch len(statusMatches) {
	case 0:
		var avail []string
		for _, tr := range transitions {
			avail = append(avail, fmt.Sprintf("%s (%s -> %s)", tr.ID, tr.Name, tr.ToStatus))
		}
		hint := "no transitions available for this issue"
		if len(avail) > 0 {
			hint = "available transitions: " + strings.Join(avail, "; ")
		}
		return nil, output.NewError(output.ExitNotFound, "transition_not_found",
			fmt.Sprintf("transition %q not available", spec), hint)
	case 1:
		t := statusMatches[0]
		return &t, nil
	default:
		return nil, ambigErr(statusMatches)
	}
}

func newJiraIssueTransitionCmd(a *app) *cobra.Command {
	var commentFlag, commentFileFlag, resolutionFlag, fieldsJSONFlag string
	var fieldFlags []string

	cmd := &cobra.Command{
		Use:     "transition TARGET TRANSITION",
		Short:   "Transition a Jira issue to another workflow status (preview unless --yes)",
		Long:    "Execute a Jira workflow transition matched by transition ID, transition name, or target status name (case-insensitive). Validates required transition fields before preview or execution.",
		Example: "  atlctl jira issue transition PROJ-123 'Start Progress' --yes\n  atlctl jira issue transition PROJ-123 Resolved --resolution Fixed --comment 'Deployed' --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if commentFileFlag == "-" && fieldsJSONFlag == "-" {
				return output.NewError(output.ExitUsage, "conflicting_stdin",
					"only one input can be read from stdin ('-')", "")
			}
			comment, hasComment, err := readTextInput(commentFlag, cmd.Flags().Changed("comment"), commentFileFlag, false, "comment", a.rt.In)
			if err != nil {
				return err
			}
			extraJSON, err := readFieldsJSON(fieldsJSONFlag, a.rt.In)
			if err != nil {
				return err
			}
			assigns, err := parseFieldAssignments(fieldFlags)
			if err != nil {
				return err
			}
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			issue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{CommentLimit: 0})
			if err != nil {
				return err
			}
			transitions, err := jc.GetTransitions(cmd.Context(), target.Key)
			if err != nil {
				return err
			}
			tr, err := matchTransition(transitions, args[1])
			if err != nil {
				return err
			}

			trMeta := make([]jira.FieldMeta, 0, len(tr.Fields))
			trByID := make(map[string]jira.FieldMeta, len(tr.Fields))
			for _, f := range tr.Fields {
				fm := jira.FieldMeta{
					ID:              f.ID,
					Name:            f.Name,
					Required:        f.Required,
					Schema:          f.Schema,
					Operations:      []string{},
					AllowedValues:   f.AllowedValues,
					HasDefaultValue: f.HasDefaultValue,
				}
				trMeta = append(trMeta, fm)
				trByID[f.ID] = fm
			}

			fields := map[string]any{}
			if strings.TrimSpace(resolutionFlag) != "" {
				fm, ok := trByID["resolution"]
				if !ok {
					return output.NewError(output.ExitUsage, "field_not_on_screen",
						fmt.Sprintf("transition %q has no resolution field on its screen; --resolution cannot be set", tr.Name),
						"inspect fields with: atlctl jira issue transitions "+target.Key)
				}
				val, err := jira.CoerceFieldValue(fm, resolutionFlag)
				if err != nil {
					return err
				}
				fields["resolution"] = val
			}
			for _, fa := range assigns {
				fm, err := jira.MatchFieldMeta(trMeta, fa.key)
				if err != nil {
					return withHint(err,
						fmt.Sprintf("inspect fields with: atlctl jira issue transitions %s", target.Key),
						"unknown_field")
				}
				val, err := jira.CoerceFieldValue(*fm, fa.val)
				if err != nil {
					return err
				}
				fields[fm.ID] = val
			}
			for k, v := range extraJSON {
				fields[k] = v
			}

			var missing []string
			for _, f := range tr.Fields {
				if !f.Required || f.HasDefaultValue {
					continue
				}
				if val, ok := fields[f.ID]; !ok || isEmptyFieldValue(val) {
					missing = append(missing, fmt.Sprintf("%s (%s)", f.Name, f.ID))
				}
			}
			if len(missing) > 0 {
				return output.NewError(output.ExitUsage, "missing_required_fields",
					fmt.Sprintf("missing required fields for transition %q: %s", tr.Name, strings.Join(missing, ", ")),
					fmt.Sprintf("inspect fields with: atlctl jira issue transitions %s", target.Key))
			}

			var warnings []string
			if hasComment {
				warnings = safety.CheckJiraWikiWarnings(comment)
			}

			op := fmt.Sprintf("transition %s (%s): %s -> %s", target.Key, issue.Summary, issue.Status, tr.ToStatus)
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "Transition: %s (id %s) | %s -> %s\n", tr.Name, tr.ID, issue.Status, tr.ToStatus)
			if len(fields) > 0 {
				keys := make([]string, 0, len(fields))
				for k := range fields {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				previewBody.WriteString("Fields:\n")
				for _, k := range keys {
					label := k
					if fm, ok := trByID[k]; ok && fm.Name != "" {
						label = fmt.Sprintf("%s (%s)", fm.Name, k)
					}
					fmt.Fprintf(&previewBody, "  %s: %s\n", label, formatPreviewValue(fields[k]))
				}
			}
			if hasComment {
				previewBody.WriteString(formatQuotedBody("Comment (Jira wiki markup)", comment))
			}

			changes := map[string]any{"fields": fields, "has_comment": hasComment}
			if hasComment {
				changes["comment"] = comment
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira issue transition",
				Target:      target.Key,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    map[string]any{"issue": target.Key, "from_status": issue.Status, "to_status": tr.ToStatus, "transition_id": tr.ID},
					Changes:   changes,
					Warnings:  warnings,
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), warnings)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					if err := jc.DoTransition(cmd.Context(), target.Key, tr.ID, fields, comment); err != nil {
						return nil, nil, nil, err
					}
					issueURL := fmt.Sprintf("%s/browse/%s", res.InstanceURL, target.Key)
					result := map[string]any{
						"key":           target.Key,
						"transition_id": tr.ID,
						"from_status":   issue.Status,
						"to_status":     tr.ToStatus,
						"url":           issueURL,
					}
					details := map[string]any{
						"key":           target.Key,
						"transition_id": tr.ID,
						"from_status":   issue.Status,
						"to_status":     tr.ToStatus,
					}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Transitioned %s: %s -> %s (via %s)\n", target.Key, issue.Status, tr.ToStatus, tr.Name)
						fmt.Fprintf(&b, "URL: %s\n", issueURL)
						return b.String()
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
	cmd.Flags().StringArrayVar(&fieldFlags, "field", nil, "Transition field NAME_OR_ID=VALUE (repeatable)")
	cmd.Flags().StringVar(&fieldsJSONFlag, "fields-json", "", "JSON object file merged into transition fields ('-' for stdin) (keys are field IDs)")
	cmd.Flags().StringVar(&commentFlag, "comment", "", "Transition comment (Jira wiki markup)")
	cmd.Flags().StringVar(&commentFileFlag, "comment-file", "", "Read transition comment from FILE ('-' for stdin)")
	cmd.Flags().StringVar(&resolutionFlag, "resolution", "", "Resolution name (shortcut for --field resolution=NAME)")
	return cmd
}

func matchLinkType(types []jira.LinkType, spec string) (lt jira.LinkType, swap bool, phrase string, err error) {
	trimmed := strings.TrimSpace(spec)
	var direct []jira.LinkType
	for _, t := range types {
		if strings.EqualFold(t.Name, trimmed) || strings.EqualFold(t.Outward, trimmed) {
			direct = append(direct, t)
		}
	}
	if len(direct) == 1 {
		return direct[0], false, direct[0].Outward, nil
	}
	if len(direct) > 1 {
		names := make([]string, 0, len(direct))
		for _, t := range direct {
			names = append(names, t.Name)
		}
		return jira.LinkType{}, false, "", output.NewError(output.ExitUsage, "ambiguous_link_type",
			fmt.Sprintf("link type %q matches multiple types: %s", spec, strings.Join(names, ", ")),
			"run 'atlctl jira link types' and pass the exact link type name")
	}

	var inward []jira.LinkType
	for _, t := range types {
		if strings.EqualFold(t.Inward, trimmed) {
			inward = append(inward, t)
		}
	}
	if len(inward) == 1 {
		return inward[0], true, inward[0].Inward, nil
	}
	if len(inward) > 1 {
		names := make([]string, 0, len(inward))
		for _, t := range inward {
			names = append(names, t.Name)
		}
		return jira.LinkType{}, false, "", output.NewError(output.ExitUsage, "ambiguous_link_type",
			fmt.Sprintf("link phrase %q matches multiple types: %s", spec, strings.Join(names, ", ")),
			"run 'atlctl jira link types' and pass the exact link type name")
	}

	names := make([]string, 0, len(types))
	for _, t := range types {
		names = append(names, fmt.Sprintf("%s (%s / %s)", t.Name, t.Outward, t.Inward))
	}
	return jira.LinkType{}, false, "", output.NewError(output.ExitUsage, "unknown_link_type",
		fmt.Sprintf("unknown Jira link type %q", spec),
		"available link types: "+strings.Join(names, "; "))
}

func newJiraLinkCreateCmd(a *app) *cobra.Command {
	var commentFlag string
	cmd := &cobra.Command{
		Use:     "create FROM TYPE TO",
		Short:   "Create a link between two Jira issues (preview unless --yes)",
		Long:    "Create a Jira issue link: FROM <outward-phrase> TO. TYPE may be a link type name, outward phrase, or inward phrase (inward phrase automatically swaps direction). Rejects cross-instance links with exit code 3.",
		Example: "  atlctl jira link create PROJ-1 blocks PROJ-2\n  atlctl jira link create PROJ-1 'is blocked by' PROJ-2 --yes",
		Args:    cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, jc, fromTarget, toTarget, err := a.resolveJiraPair(cmd.Context(), args[0], args[2])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			types, err := jc.GetLinkTypes(cmd.Context())
			if err != nil {
				return err
			}
			lt, swap, phrase, err := matchLinkType(types, args[1])
			if err != nil {
				return err
			}
			fromIssue, err := jc.GetIssue(cmd.Context(), fromTarget.Key, jira.GetIssueOptions{CommentLimit: 0})
			if err != nil {
				return err
			}
			toIssue, err := jc.GetIssue(cmd.Context(), toTarget.Key, jira.GetIssueOptions{CommentLimit: 0})
			if err != nil {
				return err
			}
			inwardKey, outwardKey := fromTarget.Key, toTarget.Key
			if swap {
				inwardKey, outwardKey = toTarget.Key, fromTarget.Key
			}
			comment := strings.ReplaceAll(commentFlag, "\r\n", "\n")
			var warnings []string
			if comment != "" {
				warnings = safety.CheckJiraWikiWarnings(comment)
			}

			op := fmt.Sprintf("link %s (%s) %s %s (%s) (type: %s)", fromTarget.Key, fromIssue.Summary, phrase, toTarget.Key, toIssue.Summary, lt.Name)
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "Direction: %s %s %s (inwardIssue=%s, outwardIssue=%s)\n",
				fromTarget.Key, phrase, toTarget.Key, inwardKey, outwardKey)
			if comment != "" {
				previewBody.WriteString(formatQuotedBody("Comment", comment))
			}

			changes := map[string]any{"inward_issue": inwardKey, "outward_issue": outwardKey, "phrase": phrase}
			if comment != "" {
				changes["comment"] = comment
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira link create",
				Target:      fromTarget.Key + "->" + toTarget.Key,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target: map[string]any{
						"from":         fromTarget.Key,
						"from_summary": fromIssue.Summary,
						"to":           toTarget.Key,
						"to_summary":   toIssue.Summary,
						"type":         lt.Name,
					},
					Changes:  changes,
					Warnings: warnings,
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), warnings)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					if err := jc.CreateLink(cmd.Context(), lt.Name, inwardKey, outwardKey, comment); err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"from": fromTarget.Key, "to": toTarget.Key, "type": lt.Name, "phrase": phrase}
					details := map[string]any{"from": fromTarget.Key, "to": toTarget.Key, "type": lt.Name}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Linked %s %s %s (%s)\n", fromTarget.Key, phrase, toTarget.Key, lt.Name)
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
	cmd.Flags().StringVar(&commentFlag, "comment", "", "Optional comment to attach with the link")
	return cmd
}

func newJiraAttachmentUploadCmd(a *app) *cobra.Command {
	var nameFlag string
	cmd := &cobra.Command{
		Use:     "upload TARGET FILE...",
		Short:   "Upload one or more files to a Jira issue (preview unless --yes)",
		Long:    "Upload local files to TARGET with explicit per-part Content-Type headers. Rejects directories; warns on filenames outside [A-Za-z0-9._-] (which break Jira wiki !name|thumbnail! embeds); exits 8 if server omits any uploaded file.",
		Example: "  atlctl jira attachment upload PROJ-123 screenshot.png\n  atlctl jira attachment upload PROJ-123 ./out.log --name debug.log --yes",
		Args:    cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := args[1:]
			trimmedName := strings.TrimSpace(nameFlag)
			if trimmedName != "" {
				if len(paths) > 1 {
					return output.NewError(output.ExitUsage, "invalid_name_flag",
						"--name can only be used when uploading a single file", "")
				}
				if strings.ContainsAny(trimmedName, "/\\\x00") || trimmedName == "." || trimmedName == ".." {
					return output.NewError(output.ExitUsage, "invalid_name_flag",
						fmt.Sprintf("invalid --name %q: must be a plain filename without path separators", nameFlag), "")
				}
			}

			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			type plannedFile struct {
				path string
				name string
				size int64
				mime string
			}
			planned := make([]plannedFile, 0, len(paths))
			uploadFiles := make([]jira.UploadFile, 0, len(paths))
			var warnings []string

			for _, p := range paths {
				fi, err := os.Stat(p)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						return output.WrapError(output.ExitUsage, "file_not_found", fmt.Sprintf("file not found: %s", p), "", err)
					}
					return output.WrapError(output.ExitError, "file_stat_error", fmt.Sprintf("stat %s: %v", p, err), "", err)
				}
				if fi.IsDir() {
					return output.NewError(output.ExitUsage, "directory_not_allowed",
						fmt.Sprintf("cannot upload directory %s; specify individual files", p), "")
				}
				if !fi.Mode().IsRegular() {
					return output.NewError(output.ExitUsage, "not_regular_file",
						fmt.Sprintf("cannot upload %s: not a regular file", p), "")
				}
				name := trimmedName
				if name == "" {
					name = strings.TrimSpace(filepath.Base(p))
				}
				ct := attach.DetectMIME(name)
				planned = append(planned, plannedFile{path: p, name: name, size: fi.Size(), mime: ct})
				uploadFiles = append(uploadFiles, jira.UploadFile{Path: p, Name: name, ContentType: ct})
				if !safeJiraFilenameRe.MatchString(name) {
					warnings = append(warnings, fmt.Sprintf("filename %q contains characters outside [A-Za-z0-9._-]; Jira wiki image embed (!name|thumbnail!) will not work", name))
				}
			}

			issue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{CommentLimit: 0})
			if err != nil {
				return err
			}

			op := fmt.Sprintf("upload %d attachment(s) to %s (%s)", len(planned), target.Key, issue.Summary)
			tbl := output.Table{Headers: []string{"NAME", "SIZE", "TYPE", "PATH"}}
			previewFiles := make([]map[string]any, 0, len(planned))
			for _, pf := range planned {
				tbl.Rows = append(tbl.Rows, []string{pf.name, output.FormatBytes(pf.size), pf.mime, pf.path})
				previewFiles = append(previewFiles, map[string]any{
					"name": pf.name, "size": pf.size, "mime_type": pf.mime, "path": pf.path,
				})
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira attachment upload",
				Target:      target.Key,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    map[string]any{"issue": target.Key, "summary": issue.Summary},
					Changes:   map[string]any{"files": previewFiles},
					Warnings:  warnings,
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, tbl.Render(""), warnings)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					uploaded, err := jc.UploadAttachments(cmd.Context(), target.Key, uploadFiles)
					if err != nil {
						return nil, nil, nil, err
					}
					byName := map[string][]jira.Attachment{}
					for _, u := range uploaded {
						byName[u.Filename] = append(byName[u.Filename], u)
					}

					type rowResult struct {
						ID       string `json:"id,omitempty"`
						Filename string `json:"filename"`
						Size     int64  `json:"size"`
						MIMEType string `json:"mime_type"`
						Status   string `json:"status"`
					}
					results := make([]rowResult, 0, len(planned))
					confirmed := 0
					for _, pf := range planned {
						if list := byName[pf.name]; len(list) > 0 {
							att := list[0]
							byName[pf.name] = list[1:]
							confirmed++
							results = append(results, rowResult{
								ID: att.ID, Filename: att.Filename, Size: att.Size, MIMEType: att.MIMEType, Status: "uploaded",
							})
						} else {
							results = append(results, rowResult{
								Filename: pf.name, Size: pf.size, MIMEType: pf.mime, Status: "missing",
							})
						}
					}

					outTbl := output.Table{Headers: []string{"ID", "SIZE", "TYPE", "STATUS", "NAME"}}
					for _, r := range results {
						id := r.ID
						if id == "" {
							id = "—"
						}
						outTbl.Rows = append(outTbl.Rows, []string{id, output.FormatBytes(r.Size), r.MIMEType, r.Status, r.Filename})
					}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						b.WriteString(outTbl.Render(""))
						fmt.Fprintf(&b, "uploaded %d of %d file(s) to %s\n", confirmed, len(planned), target.Key)
						return b.String()
					}
					journalFiles := make([]map[string]any, 0, len(results))
					for _, r := range results {
						journalFiles = append(journalFiles, map[string]any{
							"id":       r.ID,
							"filename": r.Filename,
							"size":     r.Size,
							"status":   r.Status,
						})
					}
					resPayload := map[string]any{"issue": target.Key, "files": results}
					details := map[string]any{
						"key":       target.Key,
						"uploaded":  confirmed,
						"requested": len(planned),
						"files":     journalFiles,
					}
					if confirmed < len(planned) {
						return resPayload, details, render, output.NewError(output.ExitPartial, "partial_upload",
							fmt.Sprintf("only %d of %d attachment(s) confirmed by Jira", confirmed, len(planned)), "")
					}
					return resPayload, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
	cmd.Flags().StringVar(&nameFlag, "name", "", "Override uploaded filename (only with a single file)")
	return cmd
}

func findAttachmentMentions(issue *jira.Issue, filename string) []string {
	if filename == "" {
		return nil
	}
	containsRef := func(text string) bool {
		return strings.Contains(text, "!"+filename+"!") ||
			strings.Contains(text, "!"+filename+"|") ||
			strings.Contains(text, "[^"+filename+"]") ||
			strings.Contains(text, "|^"+filename+"]")
	}
	var places []string
	if containsRef(issue.Description) {
		places = append(places, "description")
	}
	for _, cm := range issue.Comments.Items {
		if containsRef(cm.Body) {
			places = append(places, "comment "+cm.ID)
		}
	}
	return places
}

func newJiraAttachmentDeleteCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "delete TARGET ATTACHMENT_ID",
		Short:   "Delete your own Jira issue attachment (preview unless --yes)",
		Long:    "Delete ATTACHMENT_ID from TARGET. Verifies the attachment belongs to TARGET and is authored by the authenticated user (exit 5 otherwise). Preview shows any !name or [^name] references in the issue description and comments; confirms removal after DELETE 204.",
		Example: "  atlctl jira attachment delete PROJ-123 10500\n  atlctl jira attachment delete PROJ-123 10500 --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			attID := strings.TrimSpace(args[1])
			if attID == "" {
				return output.NewError(output.ExitUsage, "invalid_attachment_id", "attachment ID must not be empty", "")
			}
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			issue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{AllComments: true})
			if err != nil {
				return err
			}
			var found *jira.Attachment
			for i := range issue.Attachments {
				if issue.Attachments[i].ID == attID {
					aCopy := issue.Attachments[i]
					found = &aCopy
					break
				}
			}
			if found == nil {
				return output.NewError(output.ExitPermission, "attachment_not_on_issue",
					fmt.Sprintf("attachment %s does not belong to issue %s (or does not exist)", attID, target.Key),
					fmt.Sprintf("run 'atlctl jira attachment list %s' to inspect attachments", target.Key))
			}

			me, err := jc.Myself(cmd.Context())
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			var authorUser, authorKey string
			if found.Author != nil {
				authorUser = found.Author.Username
				authorKey = found.Author.Key
			}
			if err := safety.CheckOwner("attachment", found.ID, authorUser, authorKey, me.Username, me.Key); err != nil {
				return err
			}

			mentions := findAttachmentMentions(issue, found.Filename)
			op := fmt.Sprintf("delete attachment %s (%s) from %s", found.ID, found.Filename, target.Key)
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "ID: %s | Name: %s | Size: %s | Type: %s\n",
				found.ID, found.Filename, output.FormatBytes(found.Size), found.MIMEType)
			fmt.Fprintf(&previewBody, "Author: %s | Created: %s\n",
				formatJiraUser(found.Author), output.FormatTime(found.Created))
			if len(mentions) > 0 {
				fmt.Fprintf(&previewBody, "Mentions in %s: %s\n", target.Key, strings.Join(mentions, ", "))
			} else {
				previewBody.WriteString("Mentions: none\n")
			}
			if mentions == nil {
				mentions = []string{}
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira attachment delete",
				Target:      target.Key + "/" + found.ID,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target: map[string]any{
						"issue":         target.Key,
						"attachment_id": found.ID,
						"filename":      found.Filename,
						"size":          found.Size,
						"author":        authorUser,
						"created":       found.Created,
					},
					Changes:  map[string]any{"mentions": mentions},
					Warnings: []string{},
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					if err := jc.DeleteAttachment(cmd.Context(), found.ID); err != nil {
						return nil, nil, nil, err
					}
					remaining, err := jc.GetAttachments(cmd.Context(), target.Key)
					if err != nil {
						return nil, nil, nil, err
					}
					for _, r := range remaining {
						if r.ID == found.ID {
							return nil, nil, nil, output.NewError(output.ExitError, "attachment_still_present",
								fmt.Sprintf("attachment %s still appears on %s after DELETE", found.ID, target.Key), "")
						}
					}
					result := map[string]any{"deleted": true, "issue": target.Key, "attachment_id": found.ID, "filename": found.Filename}
					details := map[string]any{"key": target.Key, "attachment_id": found.ID, "filename": found.Filename, "size": found.Size}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Deleted attachment %s (%s) from %s\n", found.ID, found.Filename, target.Key)
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}
}
