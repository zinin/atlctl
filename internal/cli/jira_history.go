package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
)

const (
	maxHistoryValueRunes = 80
	maxRenameHintNames   = 10
	historyTimeBoundHint = "use YYYY-MM-DD, YYYY-MM-DD HH:MM[:SS], or a timestamp with an offset such as 2026-12-01T10:00:00+03:00"
)

func newJiraIssueHistoryCmd(a *app) *cobra.Command {
	var fieldsFlag []string
	var authorsFlag []string
	var sinceFlag string
	var untilFlag string
	var reverseFlag bool

	cmd := &cobra.Command{
		Use:     "history TARGET",
		Short:   "Show who changed which Jira issue fields and when (the History tab)",
		Long:    "Print the change history of a Jira issue (the web UI's History tab) via GET /rest/api/2/issue/{key}?expand=changelog: who changed which field and when, with old and new values, oldest first. Filter with --field (name or ID; repeat it or separate with commas), --since/--until (YYYY-MM-DD, YYYY-MM-DD HH:MM[:SS], or a timestamp with an offset; inclusive) and --author (username, user key, or display name; repeat the flag for several authors). Text output shortens values to one line; --json returns full values. Limits: history only records changes made through Jira events (computed or scripted fields and values written around events never appear), values set at creation have no entries, and Jira Data Center stores field names, not IDs, so renamed custom fields appear under their old names.",
		Example: "  atlctl jira issue history PROJ-123\n  atlctl jira issue history PROJ-123 --field Status --field customfield_10500 --since 2026-12-01\n  atlctl jira issue history PROJ-123 --author ipetrov --reverse --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var fields []string
			for _, v := range fieldsFlag {
				if hasNonEmptyCSVPart(v) {
					fields = append(fields, strings.TrimSpace(v))
				}
			}
			if cmd.Flags().Changed("field") && len(fields) == 0 {
				return output.NewError(output.ExitUsage, "empty_field_filter",
					"--field requires a non-empty field name or ID", "")
			}

			var authors []string
			for _, v := range authorsFlag {
				if t := strings.TrimSpace(v); t != "" {
					authors = append(authors, t)
				}
			}
			if cmd.Flags().Changed("author") && len(authors) == 0 {
				return output.NewError(output.ExitUsage, "empty_author_filter",
					"--author requires a non-empty username, user key, or display name", "")
			}

			var sinceBound, untilBound *jira.TimeBound
			if cmd.Flags().Changed("since") {
				b, err := jira.ParseTimeBound(sinceFlag)
				if err != nil {
					return output.WrapError(output.ExitUsage, "invalid_time",
						fmt.Sprintf("invalid --since value %q: %v", sinceFlag, err), historyTimeBoundHint, err)
				}
				sinceBound = &b
			}
			if cmd.Flags().Changed("until") {
				b, err := jira.ParseTimeBound(untilFlag)
				if err != nil {
					return output.WrapError(output.ExitUsage, "invalid_time",
						fmt.Sprintf("invalid --until value %q: %v", untilFlag, err), historyTimeBoundHint, err)
				}
				untilBound = &b
			}
			if sinceBound != nil && untilBound != nil && jira.TimeRangeEmpty(*sinceBound, *untilBound) {
				return output.NewError(output.ExitUsage, "invalid_time_range",
					"--since is after --until; the time range is empty", "")
			}

			if _, err := profile.ParseJiraTarget(args[0]); err != nil {
				return err
			}

			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}

			h, err := jc.GetIssueHistory(cmd.Context(), target.Key, jira.HistoryOptions{
				Fields:  fields,
				Authors: authors,
				Since:   sinceBound,
				Until:   untilBound,
			})
			if err != nil {
				return err
			}

			if reverseFlag {
				slices.Reverse(h.Histories)
			}

			if a.rt != nil && a.rt.Err != nil {
				for _, warn := range historyWarnings(h) {
					_, _ = fmt.Fprintln(a.rt.Err, warn)
				}
			}

			w := a.writer()
			if a.flags.Output != "" {
				var content string
				if w.JSON {
					b, merr := output.MarshalEnvelopeIndented(res.ProfileName, res.InstanceURL, h)
					if merr != nil {
						return merr
					}
					content = string(b)
				} else {
					content = formatIssueHistoryText(res, h)
				}
				return w.WriteToFile(a.flags.Output, content, res.ProfileName, res.InstanceURL)
			}
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, h)
			}
			return w.WriteText(formatIssueHistoryText(res, h))
		},
	}

	cmd.Flags().StringArrayVar(&fieldsFlag, "field", nil, "Filter by field name or ID (repeatable or comma-separated)")
	cmd.Flags().StringVar(&sinceFlag, "since", "", "Include changes at or after this date/time (inclusive)")
	cmd.Flags().StringVar(&untilFlag, "until", "", "Include changes at or before this date/time (inclusive)")
	cmd.Flags().StringArrayVar(&authorsFlag, "author", nil, "Filter by author username, user key, or display name (repeatable)")
	cmd.Flags().BoolVar(&reverseFlag, "reverse", false, "Show newest changes first")
	return cmd
}

func hasNonEmptyCSVPart(s string) bool {
	for _, p := range strings.Split(s, ",") {
		if strings.TrimSpace(p) != "" {
			return true
		}
	}
	return false
}

func historyWarnings(h *jira.IssueHistory) []string {
	if h == nil {
		return nil
	}
	d := h.Diagnostics
	var warnings []string
	if h.Truncated {
		warnings = append(warnings, fmt.Sprintf(
			"warning: Jira returned %d of %d history records; the rest is not available through the REST API",
			d.Fetched, d.ReportedTotal,
		))
	}
	if d.UnparsedDates > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"warning: %d history record(s) excluded by --since/--until: their timestamps could not be parsed",
			d.UnparsedDates,
		))
	}
	for _, spec := range d.UnmatchedFields {
		warnings = append(warnings, fmt.Sprintf(
			"warning: --field %q is not a Jira field and does not occur in this issue's history",
			spec,
		))
	}
	for _, amb := range d.AmbiguousFields {
		warnings = append(warnings, fmt.Sprintf(
			"warning: --field %q matches several fields (%s); pass a field ID to narrow the result",
			amb.Spec, strings.Join(amb.FieldIDs, ", "),
		))
	}
	for _, m := range d.OrphanNameMatches {
		warnings = append(warnings, fmt.Sprintf(
			"warning: --field %q also matched history entries of a renamed or deleted custom field with this name; pass a field ID (%s) to get only current fields",
			m.Spec, strings.Join(m.FieldIDs, ", "),
		))
	}
	for _, c := range d.PseudoFieldClashes {
		warnings = append(warnings, fmt.Sprintf(
			"warning: --field %q matches both a Jira history pseudo-field (no field ID) and custom field(s) %s with that name; pass a field ID to get only the custom field",
			c.Spec, strings.Join(c.FieldIDs, ", "),
		))
	}
	for _, sh := range d.SharedNames {
		warnings = append(warnings, fmt.Sprintf(
			"warning: history field name %q is shared by fields %s; Jira Data Center stores only names in history, so these changes may belong to any of them",
			sh.Name, strings.Join(sh.FieldIDs, ", "),
		))
	}
	for _, author := range d.UnmatchedAuthors {
		warnings = append(warnings, fmt.Sprintf(
			"warning: --author %q did not match any author in this issue's history",
			author,
		))
	}
	if len(d.UnknownCustomNames) > 0 {
		limit := len(d.UnknownCustomNames)
		more := 0
		if limit > maxRenameHintNames {
			more = limit - maxRenameHintNames
			limit = maxRenameHintNames
		}
		quoted := make([]string, limit)
		for i := 0; i < limit; i++ {
			quoted[i] = fmt.Sprintf("%q", d.UnknownCustomNames[i])
		}
		listed := strings.Join(quoted, ", ")
		if more > 0 {
			listed += fmt.Sprintf(", … and %d more", more)
		}
		warnings = append(warnings, fmt.Sprintf(
			"hint: the history also has custom fields that are not current Jira fields (renamed or deleted): %s; if one of them is an old name of the field you need, add it to --field",
			listed,
		))
	}
	return warnings
}

func formatIssueHistoryText(res profile.Resolved, h *jira.IssueHistory) string {
	key, _ := output.OneLine(h.Key, 0)
	summary, _ := output.OneLine(h.Summary, 0)
	var b strings.Builder
	b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
	b.WriteByte('\n')
	fmt.Fprintf(&b, "%s: %s\n", key, summary)
	if len(h.Histories) == 0 {
		if h.Total == 0 {
			fmt.Fprintf(&b, "%s: no history records\n", key)
		} else {
			b.WriteString("no history records match the filters\n")
		}
		fmt.Fprintf(&b, "shown %d of %d history records\n", h.Shown, h.Total)
		return b.String()
	}

	tbl := output.Table{Headers: []string{"DATE", "AUTHOR", "FIELD", "FROM", "TO"}}
	for _, rec := range h.Histories {
		date := output.FormatTime(rec.Created)
		author := formatHistoryAuthor(rec.Author)
		if len(rec.Items) == 0 {
			tbl.Rows = append(tbl.Rows, []string{date, author, "—", "—", "—"})
			continue
		}
		for _, it := range rec.Items {
			field := it.Field
			if strings.TrimSpace(field) == "" {
				field = "—"
			}
			tbl.Rows = append(tbl.Rows, []string{
				date,
				author,
				field,
				formatHistoryValue(it.FromString, it.From),
				formatHistoryValue(it.ToString, it.To),
			})
		}
	}
	b.WriteString(tbl.Render(""))
	fmt.Fprintf(&b, "shown %d of %d history records\n", h.Shown, h.Total)
	return b.String()
}

func formatHistoryAuthor(u *jira.User) string {
	if u == nil {
		return "—"
	}
	label := strings.TrimSpace(u.Username)
	if label == "" {
		label = strings.TrimSpace(u.DisplayName)
	}
	if label == "" {
		label = strings.TrimSpace(u.Key)
	}
	if label == "" {
		return "—"
	}
	if !u.Active && !strings.Contains(strings.ToLower(label), "(inactive)") {
		label += " (inactive)"
	}
	return label
}

func formatHistoryValue(display, raw string) string {
	v := display
	if strings.TrimSpace(v) == "" {
		v = raw
	}
	v, _ = output.OneLine(v, maxHistoryValueRunes)
	if v == "" {
		return "—"
	}
	return v
}
