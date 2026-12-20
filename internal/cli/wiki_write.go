package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/attach"
	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/confluence"
	"github.com/zinin/atlctl/internal/convert"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
	"github.com/zinin/atlctl/internal/safety"
)

func (a *app) executeWrite(
	res profile.Resolved,
	command, target string,
	preview output.PreviewData,
	renderPreview func() string,
	execFn func() (any, map[string]any, func() string, error),
) error {
	return safety.ExecuteWrite(safety.WriteRequest{
		Profile:       res.ProfileName,
		InstanceURL:   res.InstanceURL,
		Command:       command,
		Target:        target,
		Instance:      res.Instance,
		Yes:           a.flags.Yes,
		Preview:       preview,
		RenderPreview: renderPreview,
		Execute:       execFn,
		CWD:           a.cwd(),
		Writer:        a.writer(),
		Journal:       a.journal(),
	})
}

func (a *app) resolveWikiPair(ctx context.Context, rawA, rawB string) (profile.Resolved, *config.Config, *confluence.Client, profile.ConfluenceTarget, profile.ConfluenceTarget, error) {
	tA, err := profile.ParseConfluenceTarget(rawA)
	if err != nil {
		return profile.Resolved{}, nil, nil, tA, profile.ConfluenceTarget{}, err
	}
	tB, err := profile.ParseConfluenceTarget(rawB)
	if err != nil {
		return profile.Resolved{}, nil, nil, tA, tB, err
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return profile.Resolved{}, nil, nil, tA, tB, err
	}
	res, err := a.newResolver(cfg).ResolvePair(ctx,
		profile.ResolveRequest{
			Product:         profile.ProductConfluence,
			ExplicitProfile: a.effectiveProfile(),
			TargetURL:       tA.RawURL,
			CWD:             a.cwd(),
		},
		profile.ResolveRequest{
			Product:         profile.ProductConfluence,
			ExplicitProfile: a.effectiveProfile(),
			TargetURL:       tB.RawURL,
			CWD:             a.cwd(),
		},
	)
	if err != nil {
		return profile.Resolved{}, nil, nil, tA, tB, err
	}
	a.logDebugResolved(res)
	if err := profile.RequireToken(res); err != nil {
		return profile.Resolved{}, nil, nil, tA, tB, err
	}
	hc, err := a.newHTTPClient(res.InstanceURL, res.Instance)
	if err != nil {
		return profile.Resolved{}, nil, nil, tA, tB, err
	}
	return res, cfg, confluence.New(hc), tA, tB, nil
}

func inferWikiFormatFromFile(filePath string) (string, bool) {
	if filePath != "" && filePath != "-" {
		switch strings.ToLower(filepath.Ext(filePath)) {
		case ".md", ".markdown":
			return "md", true
		case ".xml", ".html", ".xhtml", ".storage":
			return "storage", true
		}
	}
	return "", false
}

func resolveWikiInputFormat(explicitFlag, filePath string) (string, error) {
	if f := strings.ToLower(strings.TrimSpace(explicitFlag)); f != "" {
		if f != "md" && f != "storage" {
			return "", output.NewError(output.ExitUsage, "invalid_format",
				fmt.Sprintf("invalid --format %q (use md or storage)", explicitFlag), "")
		}
		return f, nil
	}
	if f, ok := inferWikiFormatFromFile(filePath); ok {
		return f, nil
	}
	return "", output.NewError(output.ExitUsage, "format_required",
		"cannot infer input format; pass --format md or --format storage",
		"extensions .md -> md, .xml/.html/.storage -> storage")
}

func validateStorageInput(raw string) error {
	if err := convert.ValidateStorage(raw); err != nil {
		hint := "fix the XHTML syntax error before uploading"
		var ce *output.CLIError
		if errors.As(err, &ce) {
			switch ce.Code {
			case "storage_too_large":
				hint = "reduce the storage XHTML size before uploading"
			case "storage_too_deep":
				hint = "flatten deeply nested XHTML elements before uploading"
			}
		}
		return output.WrapError(output.ExitUsage, "invalid_storage_xhtml", err.Error(), hint, err)
	}
	return nil
}

func validateMarkdownInput(raw string) error {
	if !utf8.ValidString(raw) {
		return output.NewError(output.ExitUsage, "invalid_utf8",
			"Markdown input is not valid UTF-8", "save the file as UTF-8")
	}
	return nil
}

func requirePageContent(p *confluence.Page) error {
	if p != nil && p.Type != "" && p.Type != "page" {
		return output.NewError(output.ExitUsage, "not_a_page",
			fmt.Sprintf("content %s has type %q, expected page", p.ID, p.Type), "")
	}
	return nil
}

func validateWikiLabel(label string) error {
	if label == "" {
		return output.NewError(output.ExitUsage, "invalid_label", "label must not be empty", "")
	}
	for _, r := range label {
		if unicode.IsSpace(r) {
			return output.NewError(output.ExitUsage, "invalid_label",
				fmt.Sprintf("invalid label %q: labels cannot contain whitespace", label), "")
		}
		if unicode.IsUpper(r) {
			return output.NewError(output.ExitUsage, "invalid_label",
				fmt.Sprintf("invalid label %q: labels must be lowercase", label), "")
		}
	}
	return nil
}

func validateUploadFileName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return output.NewError(output.ExitUsage, "invalid_name_flag",
			fmt.Sprintf("invalid --name %q: must be a plain filename without path separators", name), "")
	}
	return nil
}

func formatPagePath(spaceKey string, ancestors []confluence.Ancestor, title string) string {
	parts := make([]string, 0, len(ancestors)+2)
	if spaceKey != "" {
		parts = append(parts, spaceKey)
	}
	for _, anc := range ancestors {
		parts = append(parts, anc.Title)
	}
	if title != "" {
		parts = append(parts, title)
	}
	return strings.Join(parts, " › ")
}

func newWikiPageVersionsCmd(a *app) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:     "versions TARGET",
		Short:   "List version history of a Confluence page",
		Long:    "Fetch version history for TARGET via Confluence Data Center's /rest/experimental/content/{id}/version endpoint.",
		Example: "  atlctl wiki page versions 123456\n  atlctl wiki page versions 'DEV:Architecture' --limit 20 --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, _, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			pageID, _, err := a.resolveWikiPageID(cmd.Context(), cc, target)
			if err != nil {
				return err
			}
			versions, err := cc.GetVersions(cmd.Context(), pageID, limit)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"page_id":  pageID,
					"versions": versions,
				})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(versions) == 0 {
				fmt.Fprintf(&b, "Page %s: no versions found\n", pageID)
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"NUMBER", "WHEN", "BY", "MESSAGE", "MINOR"}}
			for _, v := range versions {
				tbl.Rows = append(tbl.Rows, []string{
					strconv.Itoa(v.Number),
					output.FormatTime(v.When),
					formatWikiUser(v.By),
					v.Message,
					strconv.FormatBool(v.MinorEdit),
				})
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum versions to fetch (1..200)")
	return cmd
}

func newWikiPageCreateCmd(a *app) *cobra.Command {
	var spaceFlag, parentFlag, titleFlag, bodyFlag, bodyFileFlag, formatFlag string
	var allowDuplicateTitle bool

	cmd := &cobra.Command{
		Use:     "create",
		Short:   "Create a new Confluence page from Markdown or storage XHTML (preview unless --yes)",
		Long:    "Create a Confluence page in --space S or under --parent TARGET (which determines the space). Format is inferred from --body-file extension (.md -> md; .xml/.html/.storage -> storage) or set via --format. Checks case-insensitive title uniqueness in the space unless --allow-duplicate-title is set.",
		Example: "  atlctl wiki page create --parent 654321 --title 'New Guide' --body-file guide.md\n  atlctl wiki page create --space DEV --title 'Runbook' --body-file runbook.xml --yes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			spaceKey := strings.TrimSpace(spaceFlag)
			parentSpec := strings.TrimSpace(parentFlag)
			if spaceKey != "" && parentSpec != "" {
				return output.NewError(output.ExitUsage, "conflicting_flags",
					"--space and --parent are mutually exclusive", "")
			}
			if spaceKey == "" && parentSpec == "" {
				return output.NewError(output.ExitUsage, "missing_scope",
					"specify either --space S or --parent TARGET", "")
			}
			title := strings.TrimSpace(titleFlag)
			if title == "" {
				return output.NewError(output.ExitUsage, "missing_title", "--title is required", "")
			}
			rawBody, _, err := readTextInput(bodyFlag, cmd.Flags().Changed("body"), bodyFileFlag, true, "body", a.rt.In)
			if err != nil {
				return err
			}
			format, err := resolveWikiInputFormat(formatFlag, bodyFileFlag)
			if err != nil {
				return err
			}
			if format == "storage" {
				if err := validateStorageInput(rawBody); err != nil {
					return err
				}
			} else if err := validateMarkdownInput(rawBody); err != nil {
				return err
			}

			res, _, cc, parentTarget, err := a.resolveWiki(cmd.Context(), parentSpec)
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			parentID := ""
			parentPath := ""
			if parentSpec != "" {
				parentPage, err := a.fetchWikiPage(cmd.Context(), cc, parentTarget, 0)
				if err != nil {
					return err
				}
				if err := requirePageContent(parentPage); err != nil {
					return err
				}
				parentID = parentPage.ID
				spaceKey = parentPage.Space.Key
				parentPath = formatPagePath(parentPage.Space.Key, parentPage.Ancestors, parentPage.Title)
			}

			storageBody := rawBody
			if format == "md" {
				storageBody, err = convert.MarkdownToStorage(rawBody, convert.MarkdownToStorageOptions{
					BaseURL: res.InstanceURL,
				})
				if err != nil {
					return err
				}
				if err := validateStorageInput(storageBody); err != nil {
					return err
				}
			}

			if !allowDuplicateTitle {
				dup, err := cc.FindDuplicateTitle(cmd.Context(), spaceKey, title, "")
				if err != nil {
					return err
				}
				if dup != nil {
					return output.NewError(output.ExitConflict, "duplicate_title",
						fmt.Sprintf("page with title %q already exists in space %s (id %s)", dup.Title, spaceKey, dup.ID),
						"choose a different --title or pass --allow-duplicate-title")
				}
			}

			op := fmt.Sprintf("create page %q in space %s", title, spaceKey)
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "Space: %s | Title: %s | Format: %s\n", spaceKey, title, format)
			if parentID != "" {
				fmt.Fprintf(&previewBody, "Parent: %s (%s)\n", parentID, parentPath)
			}
			previewBody.WriteString(formatQuotedBody("Body ("+format+")", rawBody))

			return a.executeWrite(
				res, "wiki page create", spaceKey+":"+title,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"space": spaceKey, "parent_id": parentID, "title": title},
					Changes:   map[string]any{"format": format, "body_bytes": len(storageBody), "body": rawBody},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				func() (any, map[string]any, func() string, error) {
					created, err := cc.CreatePage(cmd.Context(), spaceKey, parentID, title, storageBody)
					if err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"id": created.ID, "title": created.Title, "space": spaceKey, "version": created.Version.Number, "url": created.URL}
					details := map[string]any{"page_id": created.ID, "space": spaceKey, "parent_id": parentID, "version": created.Version.Number}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Created page %s: %s (version %d)\n", created.ID, created.Title, created.Version.Number)
						fmt.Fprintf(&b, "URL: %s\n", created.URL)
						return b.String()
					}
					return result, details, render, nil
				},
			)
		},
	}
	cmd.Flags().StringVar(&spaceFlag, "space", "", "Space key (mutually exclusive with --parent)")
	cmd.Flags().StringVar(&parentFlag, "parent", "", "Parent page ID, SPACE:Title, or URL (determines space)")
	cmd.Flags().StringVar(&titleFlag, "title", "", "New page title (required)")
	cmd.Flags().StringVar(&bodyFlag, "body", "", "Page body text")
	cmd.Flags().StringVar(&bodyFileFlag, "body-file", "", "Read page body from FILE ('-' for stdin)")
	cmd.Flags().StringVar(&formatFlag, "format", "", "Input format: md or storage (inferred from --body-file extension)")
	cmd.Flags().BoolVar(&allowDuplicateTitle, "allow-duplicate-title", false, "Allow creating a page whose title matches an existing page (case-insensitive)")
	return cmd
}

func newWikiPageUpdateCmd(a *app) *cobra.Command {
	var baseVersion int
	var bodyFlag, bodyFileFlag, formatFlag, titleFlag, messageFlag string
	var minorFlag, allowDuplicateTitle, replaceBody bool

	cmd := &cobra.Command{
		Use:     "update TARGET",
		Short:   "Update a Confluence page with optimistic version check and diff preview (preview unless --yes)",
		Long:    "Update TARGET from --body-file or --body. Requires --base-version N matching the server's current version (exit 6 on mismatch). When --format md is used, verifies the current page round-trips losslessly through Markdown first (exit 6 otherwise; invisible editor metadata like ac:macro-id and empty paragraphs may be normalized on Markdown edits). Pass --replace-body with --format md to skip round-trip verification and intentionally overwrite the entire page body (previews a canonical storage diff and lists removed macros/elements). Prints 'No changes.' (exit 0) when canonical content and title are unchanged.",
		Example: "  atlctl wiki page update 123456 --base-version 12 --body-file page.xml --message 'Update section'\n  atlctl wiki page update 123456 --base-version 12 --body-file page.md --yes\n  atlctl wiki page update 123456 --base-version 12 --body-file page.md --replace-body",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if baseVersion <= 0 {
				return output.NewError(output.ExitUsage, "missing_base_version",
					"--base-version N (positive integer) is required",
					"read the current version with: atlctl wiki page get TARGET")
			}
			rawBody, _, err := readTextInput(bodyFlag, cmd.Flags().Changed("body"), bodyFileFlag, true, "body", a.rt.In)
			if err != nil {
				return err
			}
			format, err := resolveWikiInputFormat(formatFlag, bodyFileFlag)
			if err != nil {
				return err
			}
			if replaceBody && format != "md" {
				return output.NewError(output.ExitUsage, "invalid_flag_combination",
					"--replace-body can only be used with --format md",
					"remove --replace-body when updating storage XHTML directly")
			}
			if format == "storage" {
				if err := validateStorageInput(rawBody); err != nil {
					return err
				}
			} else if err := validateMarkdownInput(rawBody); err != nil {
				return err
			}

			res, cfg, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			cur, err := a.fetchWikiPage(cmd.Context(), cc, target, 0)
			if err != nil {
				return err
			}
			if err := requirePageContent(cur); err != nil {
				return err
			}
			if err := safety.CheckVersion(baseVersion, cur.Version.Number, formatWikiUser(cur.Version.By), output.FormatTime(cur.Version.When)); err != nil {
				return err
			}

			newTitle := cur.Title
			if cmd.Flags().Changed("title") {
				trimmed := strings.TrimSpace(titleFlag)
				if trimmed == "" {
					return output.NewError(output.ExitUsage, "invalid_title", "--title must not be empty", "")
				}
				newTitle = trimmed
			}

			convOpts := wikiConvertOpts(cmd.Context(), cfg, res, cc, cur.Space.Key, cur.ID)
			toStorageOpts := convert.MarkdownToStorageOptions{BaseURL: res.InstanceURL, PageID: cur.ID}

			newStorage := rawBody
			if format == "md" {
				if !replaceBody {
					ed, err := convert.CheckMarkdownEditable(cur.StorageBody, convOpts, toStorageOpts)
					if err != nil {
						return withHint(err,
							fmt.Sprintf("inspect or edit storage instead: atlctl wiki page get %s --format storage -o page.xml", cur.ID),
							"storage_too_large", "storage_parse_error", "storage_too_deep")
					}
					if !ed.Editable {
						details := map[string]any{"reasons": ed.Reasons}
						if ed.FirstDiff != nil {
							details["first_diff"] = ed.FirstDiff
						}
						return output.NewError(output.ExitConflict, "not_markdown_editable",
							fmt.Sprintf("page %s cannot be edited via Markdown without data loss (%s)", cur.ID, formatEditabilitySummary(ed)),
							fmt.Sprintf("edit storage instead: atlctl wiki page get %s --format storage -o page.xml, or pass --replace-body to overwrite from Markdown", cur.ID),
						).WithDetails(details)
					}
				}
				newStorage, err = convert.MarkdownToStorage(rawBody, toStorageOpts)
				if err != nil {
					return err
				}
				if err := validateStorageInput(newStorage); err != nil {
					return err
				}
			}

			if newTitle != cur.Title && !allowDuplicateTitle {
				dup, err := cc.FindDuplicateTitle(cmd.Context(), cur.Space.Key, newTitle, cur.ID)
				if err != nil {
					return err
				}
				if dup != nil {
					return output.NewError(output.ExitConflict, "duplicate_title",
						fmt.Sprintf("page with title %q already exists in space %s (id %s)", dup.Title, cur.Space.Key, dup.ID),
						"choose a different --title or pass --allow-duplicate-title")
				}
			}

			// Detect no-op edits after §12.4 canonicalization (§11.6).
			same, err := convert.CanonicalEqual(cur.StorageBody, newStorage, convOpts.ResolveUser, cur.Space.Key)
			if err == nil && same && newTitle == cur.Title {
				w := a.writer()
				if w.JSON {
					return w.WriteJSON(res.ProfileName, res.InstanceURL, safety.WriteResult{
						Operation: fmt.Sprintf("update page %s (%s)", cur.ID, cur.Title),
						Target:    map[string]any{"page_id": cur.ID, "version": cur.Version.Number},
						Result:    map[string]any{"page_id": cur.ID, "changed": false},
						Journal:   false,
					})
				}
				return w.WriteText(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\nNo changes.\n")
			}

			var diffText string
			var added, removed int
			quotedDiff := false
			if format == "md" && !replaceBody {
				curMD, merr := convert.StorageToMarkdown(cur.StorageBody, convOpts)
				if merr != nil {
					return withHint(merr,
						fmt.Sprintf("inspect or edit storage instead: atlctl wiki page get %s --format storage -o page.xml", cur.ID),
						"storage_too_large", "storage_parse_error", "storage_too_deep")
				}
				diffText, added, removed, _ = safety.UnifiedDiff("current (md)", "new (md)", curMD, rawBody, safety.DefaultDiffMaxLines)
			} else {
				curFmt, ferr1 := convert.FormatCanonical(cur.StorageBody)
				newFmt, ferr2 := convert.FormatCanonical(newStorage)
				if ferr1 != nil || ferr2 != nil {
					diffText, added, removed, _ = safety.UnifiedDiff("current (storage)", "new (storage)", cur.StorageBody, newStorage, safety.DefaultDiffMaxLines)
				} else {
					diffText, added, removed, _ = safety.UnifiedDiff("current (storage)", "new (storage)", curFmt, newFmt, safety.DefaultDiffMaxLines)
					if diffText == "" && !same {
						curQ, qerr1 := convert.FormatCanonicalQuoted(cur.StorageBody)
						newQ, qerr2 := convert.FormatCanonicalQuoted(newStorage)
						if qerr1 == nil && qerr2 == nil {
							qDiff, qAdd, qRem, _ := safety.UnifiedDiff("current (storage)", "new (storage)", curQ, newQ, safety.DefaultDiffMaxLines)
							if qDiff != "" {
								diffText, added, removed = qDiff, qAdd, qRem
								quotedDiff = true
							}
						}
					}
				}
			}

			warnings := []string{}
			if replaceBody {
				warnings = append(warnings, "--replace-body skips Markdown round-trip verification and overwrites the entire page body")
				lost, lerr := convert.DiffLostElements(cur.StorageBody, newStorage)
				if lerr != nil {
					warnings = append(warnings, "could not inspect current page storage for removed macros/elements")
				} else {
					warnings = append(warnings, lost...)
				}
			}

			op := fmt.Sprintf("update page %s (%s) v%d -> v%d", cur.ID, cur.Title, cur.Version.Number, cur.Version.Number+1)
			var previewBody strings.Builder
			if newTitle != cur.Title {
				fmt.Fprintf(&previewBody, "Title: %s -> %s\n", cur.Title, newTitle)
			}
			if messageFlag != "" || minorFlag {
				fmt.Fprintf(&previewBody, "Message: %q | Minor: %t\n", messageFlag, minorFlag)
			}
			if diffText != "" {
				if quotedDiff {
					previewBody.WriteString("(whitespace-only changes; text is shown quoted)\n")
				}
				previewBody.WriteString(diffText)
			} else if newTitle != cur.Title {
				previewBody.WriteString("(title change only)\n")
			} else {
				previewBody.WriteString("(body differs only in whitespace or markup that this diff does not show)\n")
			}

			changes := map[string]any{
				"title":         newTitle,
				"next_version":  cur.Version.Number + 1,
				"format":        format,
				"added_lines":   added,
				"removed_lines": removed,
				"diff":          diffText,
			}
			if replaceBody {
				changes["replace_body"] = true
			}

			return a.executeWrite(
				res, "wiki page update", cur.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"page_id": cur.ID, "title": cur.Title, "base_version": cur.Version.Number},
					Changes:   changes,
					Warnings:  warnings,
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), warnings)
				},
				func() (any, map[string]any, func() string, error) {
					details := map[string]any{"page_id": cur.ID, "version_before": cur.Version.Number, "minor": minorFlag}
					if replaceBody {
						details["replace_body"] = true
					}
					updated, err := cc.UpdatePage(cmd.Context(), cur.ID, cur.Space.Key, newTitle, cur.Version.Number+1, messageFlag, minorFlag, newStorage)
					if err != nil {
						return nil, details, nil, err
					}
					result := map[string]any{"id": updated.ID, "title": updated.Title, "version": updated.Version.Number, "url": updated.URL}
					details["page_id"] = updated.ID
					details["version_after"] = updated.Version.Number
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Updated page %s: %s (version %d -> %d)\n", updated.ID, updated.Title, cur.Version.Number, updated.Version.Number)
						fmt.Fprintf(&b, "URL: %s\n", updated.URL)
						return b.String()
					}
					return result, details, render, nil
				},
			)
		},
	}
	cmd.Flags().IntVar(&baseVersion, "base-version", 0, "Expected current page version (required; prevents overwrites)")
	cmd.Flags().StringVar(&bodyFlag, "body", "", "New page body text")
	cmd.Flags().StringVar(&bodyFileFlag, "body-file", "", "Read new page body from FILE ('-' for stdin)")
	cmd.Flags().StringVar(&formatFlag, "format", "", "Input format: md or storage (inferred from --body-file extension)")
	cmd.Flags().StringVar(&titleFlag, "title", "", "New page title")
	cmd.Flags().StringVar(&messageFlag, "message", "", "Version comment")
	cmd.Flags().BoolVar(&minorFlag, "minor", false, "Mark edit as minor")
	cmd.Flags().BoolVar(&allowDuplicateTitle, "allow-duplicate-title", false, "Allow renaming to a title that already exists in the space")
	cmd.Flags().BoolVar(&replaceBody, "replace-body", false, "Skip Markdown round-trip check and overwrite the entire page body from Markdown (shows storage diff and lost-element warnings)")
	return cmd
}

func newWikiPageMoveCmd(a *app) *cobra.Command {
	var parentFlag, positionFlag string
	cmd := &cobra.Command{
		Use:     "move TARGET",
		Short:   "Move a Confluence page under a new parent (preview unless --yes)",
		Long:    "Move TARGET relative to --parent TARGET with --position append|above|below via Confluence Data Center's movepage.action and confirm the move by polling GET /rest/api/content/{id} (up to 30s; exit 7 if unconfirmed, never auto-retried).",
		Example: "  atlctl wiki page move 123456 --parent 654321\n  atlctl wiki page move 123456 --parent 654321 --position append --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(parentFlag) == "" {
				return output.NewError(output.ExitUsage, "missing_parent", "--parent TARGET is required", "")
			}
			pos := strings.ToLower(strings.TrimSpace(positionFlag))
			if pos == "" {
				pos = "append"
			}
			if pos != "append" && pos != "above" && pos != "below" {
				return output.NewError(output.ExitUsage, "invalid_position",
					fmt.Sprintf("invalid --position %q (use append, above, or below)", positionFlag), "")
			}

			res, _, cc, pageTarget, parentTarget, err := a.resolveWikiPair(cmd.Context(), args[0], parentFlag)
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			page, err := a.fetchWikiPage(cmd.Context(), cc, pageTarget, 0)
			if err != nil {
				return err
			}
			if err := requirePageContent(page); err != nil {
				return err
			}
			destPage, err := a.fetchWikiPage(cmd.Context(), cc, parentTarget, 0)
			if err != nil {
				return err
			}
			if err := requirePageContent(destPage); err != nil {
				return err
			}
			if page.ID == destPage.ID {
				return output.NewError(output.ExitUsage, "invalid_move_target",
					fmt.Sprintf("cannot move page %s relative to itself", page.ID), "")
			}
			for _, anc := range destPage.Ancestors {
				if anc.ID == page.ID {
					return output.NewError(output.ExitUsage, "invalid_move_target",
						fmt.Sprintf("cannot move page %s into its own subtree (target %s is its descendant)", page.ID, destPage.ID), "")
				}
			}

			expectedParentID := destPage.ID
			var newPath string
			if pos == "append" {
				newAncestors := append(append([]confluence.Ancestor(nil), destPage.Ancestors...), confluence.Ancestor{ID: destPage.ID, Title: destPage.Title})
				newPath = formatPagePath(destPage.Space.Key, newAncestors, page.Title)
			} else {
				if destPage.Parent != nil {
					expectedParentID = destPage.Parent.ID
				} else {
					expectedParentID = ""
				}
				newPath = formatPagePath(destPage.Space.Key, destPage.Ancestors, page.Title) + fmt.Sprintf(" (%s %s)", pos, destPage.Title)
			}
			oldPath := formatPagePath(page.Space.Key, page.Ancestors, page.Title)
			currentParentID := ""
			if page.Parent != nil {
				currentParentID = page.Parent.ID
			}
			alreadyThere := strings.EqualFold(strings.TrimSpace(page.Space.Key), strings.TrimSpace(destPage.Space.Key)) && currentParentID == expectedParentID
			warnings := []string{}
			if alreadyThere {
				warnings = append(warnings, "page is already under this parent: the move can be requested but its new position among siblings cannot be confirmed")
			}

			op := fmt.Sprintf("move page %s (%s)", page.ID, page.Title)
			previewBody := fmt.Sprintf("From: %s\nTo:   %s\nPosition: %s (target %s)\n", oldPath, newPath, pos, destPage.ID)

			return a.executeWrite(
				res, "wiki page move", page.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"page_id": page.ID, "title": page.Title},
					Changes: map[string]any{
						"from_path": oldPath,
						"to_path":   newPath,
						"target_id": destPage.ID,
						"position":  pos,
					},
					Warnings: warnings,
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody, warnings)
				},
				func() (any, map[string]any, func() string, error) {
					moved, err := cc.MovePage(cmd.Context(), page.ID, destPage.Space.Key, destPage.ID, expectedParentID, pos, 0, 0)
					if err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"id": moved.ID, "space": moved.Space.Key, "parent": moved.Parent, "url": moved.URL, "move_confirmed": !alreadyThere}
					details := map[string]any{"page_id": moved.ID, "from_space": page.Space.Key, "to_space": moved.Space.Key, "target_id": destPage.ID, "position": pos, "move_confirmed": !alreadyThere}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Moved page %s (%s) -> %s\n", moved.ID, page.Title, formatPagePath(moved.Space.Key, moved.Ancestors, page.Title))
						if alreadyThere {
							b.WriteString("Note: the page was already under this parent, so its new position could not be confirmed; check the order in the browser.\n")
						}
						return b.String()
					}
					return result, details, render, nil
				},
			)
		},
	}
	cmd.Flags().StringVar(&parentFlag, "parent", "", "Destination parent/sibling page ID, SPACE:Title, or URL (required)")
	cmd.Flags().StringVar(&positionFlag, "position", "append", "Move position relative to --parent: append, above, or below")
	return cmd
}

func newWikiPageDeleteCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "delete TARGET",
		Short:   "Move your own childless Confluence page to trash (preview unless --yes)",
		Long:    "Move TARGET to Confluence space trash. Enforces §10.3 guards: page must be created by the authenticated user and must have zero child pages (exit 5 otherwise).",
		Example: "  atlctl wiki page delete 123456\n  atlctl wiki page delete 123456 --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, _, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			page, err := a.fetchWikiPage(cmd.Context(), cc, target, 0)
			if err != nil {
				return err
			}
			if err := requirePageContent(page); err != nil {
				return err
			}
			me, _, err := cc.CurrentUser(cmd.Context())
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			var creatorUser, creatorKey string
			if page.Created.By != nil {
				creatorUser = page.Created.By.Username
				creatorKey = page.Created.By.UserKey
			}
			if err := safety.CheckOwner("page", page.ID, creatorUser, creatorKey, me.Username, me.UserKey); err != nil {
				return err
			}
			if page.ChildrenCount > 0 || page.ChildrenCountPartial {
				countStr := strconv.Itoa(page.ChildrenCount)
				if page.ChildrenCountPartial {
					countStr += "+"
				}
				return output.NewError(output.ExitPermission, "page_has_children",
					fmt.Sprintf("cannot delete page %s (%s): page has %s child page(s)", page.ID, page.Title, countStr),
					"move or delete child pages first")
			}

			op := fmt.Sprintf("delete page %s (%s)", page.ID, page.Title)
			previewBody := fmt.Sprintf("ID: %s | Space: %s | Version: %d\nCreator: %s | Created: %s\nAction: move to space trash\n",
				page.ID, page.Space.Key, page.Version.Number, formatWikiUser(page.Created.By), output.FormatTime(page.Created.When))

			return a.executeWrite(
				res, "wiki page delete", page.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"page_id": page.ID, "title": page.Title, "space": page.Space.Key, "version": page.Version.Number},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody, nil)
				},
				func() (any, map[string]any, func() string, error) {
					if err := cc.DeletePage(cmd.Context(), page.ID); err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"deleted": true, "status": "moved to trash", "page_id": page.ID, "title": page.Title}
					details := map[string]any{"page_id": page.ID, "space": page.Space.Key, "version": page.Version.Number}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Page %s (%s) moved to trash\n", page.ID, page.Title)
					}
					return result, details, render, nil
				},
			)
		},
	}
}

func newWikiPageRestoreCmd(a *app) *cobra.Command {
	var versionFlag int
	var messageFlag string
	var allowDuplicateTitle bool

	cmd := &cobra.Command{
		Use:     "restore TARGET",
		Short:   "Restore a Confluence page to historical version N as a new version (preview unless --yes)",
		Long:    "Fetch historical version N of TARGET and publish its title and storage body as the next version, previewing a canonicalized storage diff first. Default version message: 'Restored from version N'. Checks case-insensitive title uniqueness in the space when the historical title differs unless --allow-duplicate-title is set (exit 6 on duplicate).",
		Example: "  atlctl wiki page restore 123456 --version 10\n  atlctl wiki page restore 123456 --version 10 --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if versionFlag <= 0 {
				return output.NewError(output.ExitUsage, "missing_version", "--version N (positive integer) is required", "")
			}
			res, cfg, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			cur, err := a.fetchWikiPage(cmd.Context(), cc, target, 0)
			if err != nil {
				return err
			}
			if err := requirePageContent(cur); err != nil {
				return err
			}
			hist, _, err := cc.GetPageByID(cmd.Context(), cur.ID, versionFlag)
			if err != nil {
				return err
			}

			convOpts := wikiConvertOpts(cmd.Context(), cfg, res, cc, cur.Space.Key, cur.ID)
			same, eqErr := convert.CanonicalEqual(cur.StorageBody, hist.StorageBody, convOpts.ResolveUser, cur.Space.Key)
			if eqErr == nil && same && hist.Title == cur.Title {
				w := a.writer()
				if w.JSON {
					return w.WriteJSON(res.ProfileName, res.InstanceURL, safety.WriteResult{
						Operation: fmt.Sprintf("restore page %s (%s) from version %d", cur.ID, cur.Title, versionFlag),
						Target:    map[string]any{"page_id": cur.ID, "current_version": cur.Version.Number, "restore_version": versionFlag},
						Result:    map[string]any{"page_id": cur.ID, "changed": false},
						Journal:   false,
					})
				}
				return w.WriteText(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\nNo changes.\n")
			}

			if hist.Title != cur.Title && !allowDuplicateTitle {
				dup, err := cc.FindDuplicateTitle(cmd.Context(), cur.Space.Key, hist.Title, cur.ID)
				if err != nil {
					return err
				}
				if dup != nil {
					return output.NewError(output.ExitConflict, "duplicate_title",
						fmt.Sprintf("page with title %q already exists in space %s (id %s)", dup.Title, cur.Space.Key, dup.ID),
						"rename the other page first or pass --allow-duplicate-title")
				}
			}

			msg := strings.TrimSpace(messageFlag)
			if msg == "" {
				msg = fmt.Sprintf("Restored from version %d", versionFlag)
			}

			curFmt, err1 := convert.FormatCanonical(cur.StorageBody)
			histFmt, err2 := convert.FormatCanonical(hist.StorageBody)
			var diffText string
			var added, removed int
			quotedDiff := false
			histLabel := fmt.Sprintf("version %d", versionFlag)
			if err1 != nil || err2 != nil {
				diffText, added, removed, _ = safety.UnifiedDiff("current", histLabel, cur.StorageBody, hist.StorageBody, safety.DefaultDiffMaxLines)
			} else {
				diffText, added, removed, _ = safety.UnifiedDiff("current", histLabel, curFmt, histFmt, safety.DefaultDiffMaxLines)
				if diffText == "" && !same {
					curQ, qerr1 := convert.FormatCanonicalQuoted(cur.StorageBody)
					histQ, qerr2 := convert.FormatCanonicalQuoted(hist.StorageBody)
					if qerr1 == nil && qerr2 == nil {
						qDiff, qAdd, qRem, _ := safety.UnifiedDiff("current", histLabel, curQ, histQ, safety.DefaultDiffMaxLines)
						if qDiff != "" {
							diffText, added, removed = qDiff, qAdd, qRem
							quotedDiff = true
						}
					}
				}
			}

			op := fmt.Sprintf("restore page %s (%s) from version %d -> v%d", cur.ID, cur.Title, versionFlag, cur.Version.Number+1)
			var previewBody strings.Builder
			if hist.Title != cur.Title {
				fmt.Fprintf(&previewBody, "Title: %s -> %s\n", cur.Title, hist.Title)
			}
			fmt.Fprintf(&previewBody, "Message: %s\n", msg)
			if diffText != "" {
				if quotedDiff {
					previewBody.WriteString("(whitespace-only changes; text is shown quoted)\n")
				}
				previewBody.WriteString(diffText)
			} else if eqErr == nil && same {
				previewBody.WriteString("(no body changes)\n")
			} else {
				previewBody.WriteString("(body differs only in whitespace or markup that this diff does not show)\n")
			}

			return a.executeWrite(
				res, "wiki page restore", cur.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"page_id": cur.ID, "current_version": cur.Version.Number, "restore_version": versionFlag},
					Changes:   map[string]any{"title": hist.Title, "message": msg, "added_lines": added, "removed_lines": removed, "diff": diffText},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				func() (any, map[string]any, func() string, error) {
					updated, err := cc.UpdatePage(cmd.Context(), cur.ID, cur.Space.Key, hist.Title, cur.Version.Number+1, msg, false, hist.StorageBody)
					if err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"id": updated.ID, "title": updated.Title, "version": updated.Version.Number, "restored_from": versionFlag, "url": updated.URL}
					details := map[string]any{"page_id": updated.ID, "restored_from": versionFlag, "version_before": cur.Version.Number, "version_after": updated.Version.Number}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Restored page %s from version %d as version %d\n", updated.ID, versionFlag, updated.Version.Number)
						fmt.Fprintf(&b, "URL: %s\n", updated.URL)
						return b.String()
					}
					return result, details, render, nil
				},
			)
		},
	}
	cmd.Flags().IntVar(&versionFlag, "version", 0, "Historical version number N to restore (required)")
	cmd.Flags().StringVar(&messageFlag, "message", "", "Version comment (default: 'Restored from version N')")
	cmd.Flags().BoolVar(&allowDuplicateTitle, "allow-duplicate-title", false, "Allow restoring a title that already exists in the space (case-insensitive)")
	return cmd
}

func newWikiCommentAddCmd(a *app) *cobra.Command {
	var bodyFlag, bodyFileFlag, formatFlag, replyToFlag string
	cmd := &cobra.Command{
		Use:     "add TARGET",
		Short:   "Add a comment (or threaded reply) to a Confluence page (preview unless --yes)",
		Long:    "Post a footer comment or threaded reply (--reply-to COMMENT_ID) to TARGET. Defaults to md (converted to Confluence storage XHTML); with --body-file, .xml/.html/.xhtml/.storage extensions imply storage unless --format is given.",
		Example: "  atlctl wiki comment add 123456 --body 'Looks good!'\n  atlctl wiki comment add 123456 --body-file reply.md --reply-to 9001 --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rawBody, _, err := readTextInput(bodyFlag, cmd.Flags().Changed("body"), bodyFileFlag, true, "body", a.rt.In)
			if err != nil {
				return err
			}
			var format string
			if cmd.Flags().Changed("format") {
				format = strings.ToLower(strings.TrimSpace(formatFlag))
				if format == "" {
					format = "md"
				}
				if format != "md" && format != "storage" {
					return output.NewError(output.ExitUsage, "invalid_format",
						fmt.Sprintf("invalid --format %q (use md or storage)", formatFlag), "")
				}
			} else if inferred, ok := inferWikiFormatFromFile(bodyFileFlag); ok {
				format = inferred
			} else {
				format = "md"
			}
			if format == "storage" {
				if err := validateStorageInput(rawBody); err != nil {
					return err
				}
			} else if err := validateMarkdownInput(rawBody); err != nil {
				return err
			}

			res, _, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			page, err := a.fetchWikiPage(cmd.Context(), cc, target, 0)
			if err != nil {
				return err
			}

			storageBody := rawBody
			if format == "md" {
				storageBody, err = convert.MarkdownToStorage(rawBody, convert.MarkdownToStorageOptions{
					BaseURL: res.InstanceURL,
					PageID:  page.ID,
				})
				if err != nil {
					return err
				}
				if err := validateStorageInput(storageBody); err != nil {
					return err
				}
			}

			replyTo := strings.TrimSpace(replyToFlag)
			op := fmt.Sprintf("add comment to page %s (%s)", page.ID, page.Title)
			var previewBody strings.Builder
			if replyTo != "" {
				fmt.Fprintf(&previewBody, "Reply to comment: %s\n", replyTo)
			}
			previewBody.WriteString(formatQuotedBody("Body ("+format+")", rawBody))

			return a.executeWrite(
				res, "wiki comment add", page.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"page_id": page.ID, "title": page.Title, "reply_to": replyTo},
					Changes:   map[string]any{"format": format, "body": rawBody},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				func() (any, map[string]any, func() string, error) {
					cm, err := cc.AddComment(cmd.Context(), page.ID, replyTo, storageBody)
					if err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"id": cm.ID, "page_id": page.ID, "reply_to": replyTo, "url": page.URL}
					details := map[string]any{"page_id": page.ID, "comment_id": cm.ID}
					if replyTo != "" {
						details["reply_to"] = replyTo
					}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Added comment %s to page %s (%s)\n", cm.ID, page.ID, page.Title)
						return b.String()
					}
					return result, details, render, nil
				},
			)
		},
	}
	cmd.Flags().StringVar(&bodyFlag, "body", "", "Comment text")
	cmd.Flags().StringVar(&bodyFileFlag, "body-file", "", "Read comment text from FILE ('-' for stdin)")
	cmd.Flags().StringVar(&formatFlag, "format", "md", "Input format: md or storage")
	cmd.Flags().StringVar(&replyToFlag, "reply-to", "", "Parent comment ID for a threaded reply")
	return cmd
}

func newWikiCommentDeleteCmd(a *app) *cobra.Command {
	var pageFlag string
	cmd := &cobra.Command{
		Use:     "delete COMMENT_ID",
		Short:   "Delete your own Confluence comment (preview unless --yes)",
		Long:    "Delete COMMENT_ID. Pass --page TARGET (or --profile) to select the Confluence instance. Enforces ownership: only your own comments without replies can be deleted (exit 5 otherwise).",
		Example: "  atlctl wiki comment delete 9001 --page 123456\n  atlctl wiki comment delete 9001 --page 123456 --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			commentID := strings.TrimSpace(args[0])
			if commentID == "" {
				return output.NewError(output.ExitUsage, "invalid_comment_id", "COMMENT_ID must not be empty", "")
			}
			res, cfg, cc, pageTarget, err := a.resolveWiki(cmd.Context(), strings.TrimSpace(pageFlag))
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			expectedPageID := ""
			if strings.TrimSpace(pageFlag) != "" {
				pid, _, err := a.resolveWikiPageID(cmd.Context(), cc, pageTarget)
				if err != nil {
					return err
				}
				expectedPageID = pid
			}

			cm, containerPageID, err := cc.GetCommentByID(cmd.Context(), commentID)
			if err != nil {
				return err
			}
			if expectedPageID != "" {
				if containerPageID == "" {
					return output.NewError(output.ExitPermission, "comment_not_on_page",
						fmt.Sprintf("cannot verify that comment %s belongs to page %s", commentID, expectedPageID), "")
				}
				if expectedPageID != containerPageID {
					return output.NewError(output.ExitPermission, "comment_not_on_page",
						fmt.Sprintf("comment %s does not belong to page %s", commentID, expectedPageID), "")
				}
			}
			me, _, err := cc.CurrentUser(cmd.Context())
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			var authorUser, authorKey string
			if cm.Author != nil {
				authorUser = cm.Author.Username
				authorKey = cm.Author.UserKey
			}
			if err := safety.CheckOwner("comment", cm.ID, authorUser, authorKey, me.Username, me.UserKey); err != nil {
				return err
			}
			if cm.RepliesCount > 0 {
				countStr := strconv.Itoa(cm.RepliesCount)
				if cm.RepliesPartial {
					countStr += "+"
				}
				return output.NewError(output.ExitPermission, "comment_has_replies",
					fmt.Sprintf("cannot delete comment %s: it has %s reply(ies), which Confluence may delete with it", cm.ID, countStr),
					"delete the replies first or use the web UI")
			}

			bodyPreview := cm.StorageBody
			if md, cerr := convert.StorageToMarkdown(cm.StorageBody, wikiConvertOpts(cmd.Context(), cfg, res, cc, "", containerPageID)); cerr == nil {
				bodyPreview = md
			}
			op := fmt.Sprintf("delete comment %s", cm.ID)
			if containerPageID != "" {
				op = fmt.Sprintf("delete comment %s on page %s", cm.ID, containerPageID)
			}
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "ID: %s | Author: %s | Created: %s | Location: %s\n",
				cm.ID, formatWikiUser(cm.Author), output.FormatTime(cm.Created), cm.Location)
			previewBody.WriteString(formatQuotedBody("Body", bodyPreview))

			return a.executeWrite(
				res, "wiki comment delete", cm.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"comment_id": cm.ID, "page_id": containerPageID, "author": authorUser, "created": cm.Created},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				func() (any, map[string]any, func() string, error) {
					if err := cc.DeleteComment(cmd.Context(), cm.ID); err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"deleted": true, "comment_id": cm.ID, "page_id": containerPageID}
					details := map[string]any{"comment_id": cm.ID, "page_id": containerPageID}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Deleted comment %s\n", cm.ID)
					}
					return result, details, render, nil
				},
			)
		},
	}
	cmd.Flags().StringVar(&pageFlag, "page", "", "Page ID, SPACE:Title, or URL (for instance resolution and membership check)")
	return cmd
}

func newWikiLabelAddCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "add TARGET LABEL...",
		Short:   "Add one or more labels to a Confluence page (preview unless --yes)",
		Long:    "Add global labels to TARGET. Labels must be lowercase without whitespace (validated before any network request).",
		Example: "  atlctl wiki label add 123456 runbook ops\n  atlctl wiki label add 123456 runbook --yes",
		Args:    cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			labels := args[1:]
			for _, l := range labels {
				if err := validateWikiLabel(l); err != nil {
					return err
				}
			}
			res, _, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			page, err := a.fetchWikiPage(cmd.Context(), cc, target, 0)
			if err != nil {
				return err
			}

			op := fmt.Sprintf("add label(s) %s to page %s (%s)", strings.Join(labels, ", "), page.ID, page.Title)
			curLbls := "—"
			if len(page.Labels) > 0 {
				curLbls = strings.Join(page.Labels, ", ")
			}
			previewBody := fmt.Sprintf("Current labels: %s\nAdd: %s\n", curLbls, strings.Join(labels, ", "))

			return a.executeWrite(
				res, "wiki label add", page.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"page_id": page.ID, "title": page.Title},
					Changes:   map[string]any{"current_labels": page.Labels, "add": labels},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody, nil)
				},
				func() (any, map[string]any, func() string, error) {
					if err := cc.AddLabels(cmd.Context(), page.ID, labels); err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"page_id": page.ID, "added": labels}
					details := map[string]any{"page_id": page.ID, "labels": labels}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Added label(s) %s to page %s\n", strings.Join(labels, ", "), page.ID)
					}
					return result, details, render, nil
				},
			)
		},
	}
}

func newWikiLabelRemoveCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "remove TARGET LABEL",
		Short:   "Remove a label from a Confluence page (preview unless --yes)",
		Long:    "Remove LABEL from TARGET via DELETE /rest/api/content/{id}/label?name=LABEL.",
		Example: "  atlctl wiki label remove 123456 ops\n  atlctl wiki label remove 123456 ops --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			label := strings.TrimSpace(args[1])
			if label == "" || strings.ContainsAny(label, " \t\r\n") {
				return output.NewError(output.ExitUsage, "invalid_label",
					fmt.Sprintf("invalid label %q: must be non-empty without whitespace", args[1]), "")
			}
			res, _, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			page, err := a.fetchWikiPage(cmd.Context(), cc, target, 0)
			if err != nil {
				return err
			}

			op := fmt.Sprintf("remove label %q from page %s (%s)", label, page.ID, page.Title)
			curLbls := "—"
			if len(page.Labels) > 0 {
				curLbls = strings.Join(page.Labels, ", ")
			}
			previewBody := fmt.Sprintf("Current labels: %s\nRemove: %s\n", curLbls, label)

			return a.executeWrite(
				res, "wiki label remove", page.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"page_id": page.ID, "title": page.Title},
					Changes:   map[string]any{"current_labels": page.Labels, "remove": label},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody, nil)
				},
				func() (any, map[string]any, func() string, error) {
					if err := cc.RemoveLabel(cmd.Context(), page.ID, label); err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"page_id": page.ID, "removed": label}
					details := map[string]any{"page_id": page.ID, "label": label}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Removed label %q from page %s\n", label, page.ID)
					}
					return result, details, render, nil
				},
			)
		},
	}
}

func newWikiAttachmentUploadCmd(a *app) *cobra.Command {
	var commentFlag, nameFlag string
	var replaceFlag bool

	cmd := &cobra.Command{
		Use:     "upload TARGET FILE...",
		Short:   "Upload one or more files to a Confluence page (preview unless --yes)",
		Long:    "Upload local files to TARGET with X-Atlassian-Token: nocheck, minorEdit=true, and explicit per-part Content-Type. Exits 6 if an attachment with the same name already exists unless --replace is passed (which uploads a new version to /data).",
		Example: "  atlctl wiki attachment upload 123456 diagram.png\n  atlctl wiki attachment upload 123456 diagram.png --replace --comment 'Updated' --yes",
		Args:    cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := args[1:]
			if cmd.Flags().Changed("name") {
				if len(paths) > 1 {
					return output.NewError(output.ExitUsage, "invalid_name_flag",
						"--name can only be used when uploading a single file", "")
				}
				if err := validateUploadFileName(nameFlag); err != nil {
					return err
				}
			}

			res, _, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			page, err := a.fetchWikiPage(cmd.Context(), cc, target, 0)
			if err != nil {
				return err
			}
			existing, err := cc.GetAttachments(cmd.Context(), page.ID)
			if err != nil {
				return err
			}
			existingByName := make(map[string]confluence.Attachment, len(existing))
			for _, ex := range existing {
				existingByName[ex.Filename] = ex
			}

			type plannedUpload struct {
				path      string
				name      string
				size      int64
				mime      string
				replaceID string
			}
			planned := make([]plannedUpload, 0, len(paths))
			plannedNames := make(map[string]string, len(paths))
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
					return output.NewError(output.ExitUsage, "non_regular_file",
						fmt.Sprintf("cannot upload non-regular file %s", p), "")
				}
				name := filepath.Base(p)
				if cmd.Flags().Changed("name") {
					name = nameFlag
				}
				if prevPath, dup := plannedNames[name]; dup {
					return output.NewError(output.ExitUsage, "duplicate_upload_name",
						fmt.Sprintf("duplicate upload target name %q (from %s and %s)", name, prevPath, p),
						"rename one of the files or upload them separately with --name")
				}
				plannedNames[name] = p
				replaceID := ""
				if ex, dup := existingByName[name]; dup {
					if !replaceFlag {
						return output.NewError(output.ExitConflict, "attachment_exists",
							fmt.Sprintf("attachment %q already exists on page %s (id %s)", name, page.ID, ex.ID),
							"pass --replace to upload a new version")
					}
					replaceID = ex.ID
				}
				planned = append(planned, plannedUpload{
					path:      p,
					name:      name,
					size:      fi.Size(),
					mime:      attach.DetectMIME(name),
					replaceID: replaceID,
				})
			}

			op := fmt.Sprintf("upload %d attachment(s) to page %s (%s)", len(planned), page.ID, page.Title)
			tbl := output.Table{Headers: []string{"NAME", "SIZE", "TYPE", "ACTION", "PATH"}}
			previewFiles := make([]map[string]any, 0, len(planned))
			for _, pf := range planned {
				act := "create"
				if pf.replaceID != "" {
					act = "replace " + pf.replaceID
				}
				tbl.Rows = append(tbl.Rows, []string{pf.name, output.FormatBytes(pf.size), pf.mime, act, pf.path})
				previewFiles = append(previewFiles, map[string]any{
					"name": pf.name, "size": pf.size, "mime_type": pf.mime, "action": act, "path": pf.path,
				})
			}

			return a.executeWrite(
				res, "wiki attachment upload", page.ID,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"page_id": page.ID, "title": page.Title},
					Changes:   map[string]any{"files": previewFiles, "comment": commentFlag},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, tbl.Render(""), nil)
				},
				func() (any, map[string]any, func() string, error) {
					type fileOutcome struct {
						ID       string `json:"id,omitempty"`
						Filename string `json:"filename"`
						Size     int64  `json:"size"`
						MIMEType string `json:"mime_type"`
						Version  int    `json:"version,omitempty"`
						Status   string `json:"status"`
						Error    string `json:"error,omitempty"`
					}
					outcomes := make([]fileOutcome, 0, len(planned))
					journalFiles := make([]map[string]any, 0, len(planned))
					succeeded := 0
					for _, pf := range planned {
						att, uerr := cc.UploadAttachment(cmd.Context(), page.ID, confluence.UploadFile{
							Path:        pf.path,
							Name:        pf.name,
							ContentType: pf.mime,
						}, commentFlag, pf.replaceID)
						if uerr != nil {
							outcomes = append(outcomes, fileOutcome{
								Filename: pf.name, Size: pf.size, MIMEType: pf.mime, Status: "failed", Error: uerr.Error(),
							})
							continue
						}
						succeeded++
						outcomes = append(outcomes, fileOutcome{
							ID: att.ID, Filename: att.Filename, Size: att.Size, MIMEType: att.MIMEType, Version: att.Version, Status: "uploaded",
						})
						journalFiles = append(journalFiles, map[string]any{
							"id": att.ID, "filename": att.Filename, "size": att.Size, "version": att.Version,
						})
					}

					outTbl := output.Table{Headers: []string{"ID", "SIZE", "TYPE", "VERSION", "STATUS", "NAME"}}
					for _, o := range outcomes {
						id := o.ID
						if id == "" {
							id = "—"
						}
						ver := "—"
						if o.Version > 0 {
							ver = fmt.Sprintf("v%d", o.Version)
						}
						st := o.Status
						if o.Error != "" {
							st += ": " + o.Error
						}
						outTbl.Rows = append(outTbl.Rows, []string{id, output.FormatBytes(o.Size), o.MIMEType, ver, st, o.Filename})
					}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						b.WriteString(outTbl.Render(""))
						fmt.Fprintf(&b, "uploaded %d of %d file(s) to page %s\n", succeeded, len(planned), page.ID)
						return b.String()
					}
					resPayload := map[string]any{"page_id": page.ID, "files": outcomes}
					details := map[string]any{"page_id": page.ID, "uploaded": succeeded, "requested": len(planned), "files": journalFiles}
					if succeeded < len(planned) {
						return resPayload, details, render, output.NewError(output.ExitPartial, "partial_upload",
							fmt.Sprintf("only %d of %d attachment(s) uploaded to page %s", succeeded, len(planned), page.ID), "")
					}
					return resPayload, details, render, nil
				},
			)
		},
	}
	cmd.Flags().StringVar(&commentFlag, "comment", "", "Optional attachment version comment")
	cmd.Flags().BoolVar(&replaceFlag, "replace", false, "Upload a new version if an attachment with the same name exists")
	cmd.Flags().StringVar(&nameFlag, "name", "", "Override uploaded filename (only with a single file)")
	return cmd
}

func newWikiAttachmentDeleteCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "delete TARGET ATTACHMENT_ID",
		Short:   "Delete your own Confluence page attachment (preview unless --yes)",
		Long:    "Delete ATTACHMENT_ID from TARGET. Verifies the attachment belongs to TARGET and is authored by the authenticated user (exit 5 otherwise), then re-lists attachments after DELETE to catch silent permission failures.",
		Example: "  atlctl wiki attachment delete 123456 att12345\n  atlctl wiki attachment delete 123456 att12345 --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			attID := strings.TrimSpace(args[1])
			if attID == "" {
				return output.NewError(output.ExitUsage, "invalid_attachment_id", "ATTACHMENT_ID must not be empty", "")
			}
			res, _, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}
			page, err := a.fetchWikiPage(cmd.Context(), cc, target, 0)
			if err != nil {
				return err
			}
			atts, err := cc.GetAttachments(cmd.Context(), page.ID)
			if err != nil {
				return err
			}
			var found *confluence.Attachment
			for i := range atts {
				if atts[i].ID == attID {
					cp := atts[i]
					found = &cp
					break
				}
			}
			if found == nil {
				return output.NewError(output.ExitPermission, "attachment_not_on_page",
					fmt.Sprintf("attachment %s does not belong to page %s (or does not exist)", attID, page.ID),
					fmt.Sprintf("run 'atlctl wiki attachment list %s' to inspect attachments", page.ID))
			}

			me, _, err := cc.CurrentUser(cmd.Context())
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			var creatorUser, creatorKey string
			if found.Creator != nil {
				creatorUser = found.Creator.Username
				creatorKey = found.Creator.UserKey
			}
			if err := safety.CheckOwner("attachment", found.ID, creatorUser, creatorKey, me.Username, me.UserKey); err != nil {
				return err
			}

			op := fmt.Sprintf("delete attachment %s (%s) from page %s (%s)", found.ID, found.Filename, page.ID, page.Title)
			previewBody := fmt.Sprintf("ID: %s | Name: %s | Size: %s | Type: %s\nCreator: %s | Last version: v%d by %s at %s\n",
				found.ID, found.Filename, output.FormatBytes(found.Size), found.MIMEType,
				formatWikiUser(found.Creator), found.Version, formatWikiUser(found.Author), output.FormatTime(found.Created))

			return a.executeWrite(
				res, "wiki attachment delete", page.ID+"/"+found.ID,
				output.PreviewData{
					Operation: op,
					Target: map[string]any{
						"page_id":       page.ID,
						"attachment_id": found.ID,
						"filename":      found.Filename,
						"size":          found.Size,
						"creator":       creatorUser,
						"created":       found.Created,
					},
					Warnings: []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody, nil)
				},
				func() (any, map[string]any, func() string, error) {
					if err := cc.DeleteAttachment(cmd.Context(), page.ID, found.ID); err != nil {
						return nil, nil, nil, err
					}
					result := map[string]any{"deleted": true, "page_id": page.ID, "attachment_id": found.ID, "filename": found.Filename}
					details := map[string]any{"page_id": page.ID, "attachment_id": found.ID, "filename": found.Filename, "size": found.Size}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Deleted attachment %s (%s) from page %s\n", found.ID, found.Filename, page.ID)
					}
					return result, details, render, nil
				},
			)
		},
	}
}
