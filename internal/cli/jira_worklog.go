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

const maxWorklogCommentRunes = 80

func newJiraWorklogCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "worklog",
		Short: "List and manage Jira issue worklogs",
		Long:  "List, add, edit, or delete worklogs (logged time) on Jira Data Center issues.",
	}
	cmd.AddCommand(
		newJiraWorklogListCmd(a),
	)
	return cmd
}

func newJiraWorklogListCmd(a *app) *cobra.Command {
	var authorsFlag []string
	var sinceFlag string
	var untilFlag string
	var reverseFlag bool

	cmd := &cobra.Command{
		Use:     "list TARGET",
		Short:   "List worklogs (logged time) on a Jira issue",
		Long:    "List worklogs on a Jira Data Center issue via GET /rest/api/2/issue/{key}/worklog alongside its time-tracking summary, oldest first by started time. Filter with --author (username, user key, or display name; repeatable), --since/--until (YYYY-MM-DD, YYYY-MM-DD HH:MM[:SS], or a timestamp with an offset; inclusive), and --reverse (newest first). Supports --json and -o FILE. Timezone note: --since and --until values without an explicit offset use each worklog record's server offset. Caveat: if the Log Work field is hidden for the project, Jira returns an empty list, so an empty result does not prove no time was logged.",
		Example: "  atlctl jira worklog list PROJ-123\n  atlctl jira worklog list PROJ-123 --author ipetrov --since 2026-12-01 --until 2026-12-31\n  atlctl jira worklog list PROJ-123 --reverse --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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

			wl, err := jc.GetWorklogs(cmd.Context(), target.Key, jira.WorklogListOptions{
				Authors: authors,
				Since:   sinceBound,
				Until:   untilBound,
			})
			if err != nil {
				return err
			}

			if reverseFlag {
				slices.Reverse(wl.Worklogs)
			}

			if a.rt != nil && a.rt.Err != nil {
				for _, warn := range worklogWarnings(wl) {
					_, _ = fmt.Fprintln(a.rt.Err, warn)
				}
			}

			w := a.writer()
			if a.flags.Output != "" {
				var content string
				if w.JSON {
					b, merr := output.MarshalEnvelopeIndented(res.ProfileName, res.InstanceURL, wl)
					if merr != nil {
						return merr
					}
					content = string(b)
				} else {
					content = formatWorklogsText(res, wl)
				}
				return w.WriteToFile(a.flags.Output, content, res.ProfileName, res.InstanceURL)
			}
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, wl)
			}
			return w.WriteText(formatWorklogsText(res, wl))
		},
	}

	cmd.Flags().StringArrayVar(&authorsFlag, "author", nil, "Filter by author username, user key, or display name (repeatable)")
	cmd.Flags().StringVar(&sinceFlag, "since", "", "Include worklogs started at or after this date/time (inclusive; without offset uses record's server offset)")
	cmd.Flags().StringVar(&untilFlag, "until", "", "Include worklogs started at or before this date/time (inclusive; without offset uses record's server offset)")
	cmd.Flags().BoolVar(&reverseFlag, "reverse", false, "Show newest worklogs first")
	return cmd
}

func worklogWarnings(w *jira.WorklogsResult) []string {
	if w == nil {
		return nil
	}
	d := w.Diagnostics
	var warnings []string
	if w.Truncated {
		warnings = append(warnings, fmt.Sprintf(
			"warning: Jira returned %d of %d worklogs; the rest is not available through the REST API",
			d.Fetched, d.ReportedTotal,
		))
	}
	if d.UnparsedDates > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"warning: %d worklog(s) excluded by --since/--until: their timestamps could not be parsed",
			d.UnparsedDates,
		))
	}
	if d.Fetched > 0 {
		for _, author := range d.UnmatchedAuthors {
			warnings = append(warnings, fmt.Sprintf(
				"warning: --author %q did not match any author in this issue's worklogs",
				author,
			))
		}
	}
	return warnings
}

func formatWorklogsText(res profile.Resolved, w *jira.WorklogsResult) string {
	key, _ := output.OneLine(w.Key, 0)
	summary, _ := output.OneLine(w.Summary, 0)
	var b strings.Builder
	b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
	b.WriteByte('\n')
	fmt.Fprintf(&b, "%s: %s\n", key, summary)

	if len(w.Worklogs) == 0 {
		if w.Total == 0 {
			fmt.Fprintf(&b, "%s: no worklogs\n", key)
		} else {
			b.WriteString("no worklogs match the filters\n")
		}
	} else {
		tbl := output.Table{Headers: []string{"ID", "STARTED", "AUTHOR", "SPENT", "COMMENT"}}
		for _, wl := range w.Worklogs {
			id, _ := output.OneLine(wl.ID, 0)
			if id == "" {
				id = "—"
			}
			started, _ := output.OneLine(output.FormatTime(wl.Started), 0)
			if started == "" {
				started = "—"
			}
			author, _ := output.OneLine(formatHistoryAuthor(wl.Author), 0)
			if author == "" {
				author = "—"
			}
			spent, _ := output.OneLine(wl.TimeSpent, 0)
			if spent == "" {
				if wl.TimeSpentSeconds > 0 {
					spent = jira.FormatDurationHM(wl.TimeSpentSeconds)
				} else {
					spent = "—"
				}
			}
			comment, _ := output.OneLine(wl.Comment, maxWorklogCommentRunes)
			if comment == "" {
				comment = "—"
			}
			tbl.Rows = append(tbl.Rows, []string{id, started, author, spent, comment})
		}
		b.WriteString(tbl.Render(""))
	}

	shownFmt, _ := output.OneLine(w.ShownFormatted, 0)
	if shownFmt == "" {
		shownFmt = jira.FormatDurationHM(w.ShownSeconds)
	}
	fmt.Fprintf(&b, "shown %d of %d worklogs (total shown: %s)\n", w.Shown, w.Total, shownFmt)
	fmt.Fprintf(&b, "Time tracking: Original: %s | Logged: %s | Remaining: %s\n",
		formatTimeTrackingPart(w.TimeTracking.OriginalEstimate, w.TimeTracking.OriginalEstimateSeconds),
		formatTimeTrackingPart(w.TimeTracking.TimeSpent, w.TimeTracking.TimeSpentSeconds),
		formatTimeTrackingPart(w.TimeTracking.RemainingEstimate, w.TimeTracking.RemainingEstimateSeconds),
	)
	return b.String()
}

func formatTimeTrackingPart(display string, sec *int64) string {
	v, _ := output.OneLine(display, 0)
	if v != "" {
		return v
	}
	if sec != nil {
		return jira.FormatDurationHM(*sec)
	}
	return "—"
}
