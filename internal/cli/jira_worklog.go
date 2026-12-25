package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
	"github.com/zinin/atlctl/internal/safety"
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
		newJiraWorklogAddCmd(a),
		newJiraWorklogEditCmd(a),
		newJiraWorklogDeleteCmd(a),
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

	fmt.Fprintf(&b, "shown %d of %d worklogs (total shown: %s)\n", w.Shown, w.Total, w.ShownFormatted)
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

type adjustFlagInput struct {
	Mode           string
	ModeSet        bool
	NewEstimate    string
	NewEstimateSet bool
	ReduceBy       string
	ReduceBySet    bool
	IncreaseBy     string
	IncreaseBySet  bool
}

func newJiraWorklogAddCmd(a *app) *cobra.Command {
	var (
		timeFlag        string
		startedFlag     string
		commentFlag     string
		commentFileFlag string
		visFlag         string
		adjustFlag      string
		newEstFlag      string
		reduceByFlag    string
	)

	cmd := &cobra.Command{
		Use:     "add TARGET",
		Short:   "Log time (add a worklog) to a Jira issue (preview unless --yes)",
		Long:    "Log time on TARGET via POST /rest/api/2/issue/{key}/worklog. Uses strict integer duration units (w, d, h, m; e.g. 30m, 1h 30m, 1d). Without --started, defaults to now in the local timezone (re-evaluated on --yes unless pinned with --started). Without --yes, prints a preview with remaining-estimate impact, Jira wiki warnings, and duplicate-entry warnings, and exits with code 10.",
		Example: "  atlctl jira worklog add PROJ-123 --time 30m --comment 'Investigated upload timeout.'\n  atlctl jira worklog add PROJ-123 --time '1h 30m' --started '2026-12-24 10:00' --adjust-estimate leave --yes\n  atlctl jira worklog add PROJ-123 --time 2h --adjust-estimate new --new-estimate 0m --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// 1. Local validation (strictly 0 HTTP calls).
			if !cmd.Flags().Changed("time") || strings.TrimSpace(timeFlag) == "" {
				return output.NewError(output.ExitUsage, "missing_required_flags",
					"--time is required", "specify duration with units, e.g. --time 30m or --time '1h 30m'")
			}
			if _, err := jira.ParseWorklogDuration(timeFlag, nil, false); err != nil {
				return wrapFlagError("--time", err)
			}

			var err error
			now := a.now()
			var started time.Time
			var startedDefaulted bool
			if cmd.Flags().Changed("started") {
				started, err = jira.ParseWorklogStarted(startedFlag, now.Location())
				if err != nil {
					return wrapFlagError("--started", err)
				}
			} else {
				started = now.Truncate(time.Second)
				startedDefaulted = true
			}

			if cmd.Flags().Changed("comment") && cmd.Flags().Changed("comment-file") {
				return output.NewError(output.ExitUsage, "conflicting_flags",
					"--comment and --comment-file are mutually exclusive", "")
			}
			if cmd.Flags().Changed("comment-file") && strings.TrimSpace(commentFileFlag) == "" {
				return output.NewError(output.ExitUsage, "invalid_file_path",
					"--comment-file cannot be empty", "")
			}

			var vis *jira.Visibility
			if cmd.Flags().Changed("visibility") {
				if strings.TrimSpace(visFlag) == "" {
					return output.NewError(output.ExitUsage, "invalid_visibility",
						"--visibility cannot be empty (expected role:NAME or group:NAME)", "")
				}
				vis, err = jira.ParseVisibility(visFlag)
				if err != nil {
					return err
				}
			}

			adjustIn := adjustFlagInput{
				Mode:           adjustFlag,
				ModeSet:        cmd.Flags().Changed("adjust-estimate"),
				NewEstimate:    newEstFlag,
				NewEstimateSet: cmd.Flags().Changed("new-estimate"),
				ReduceBy:       reduceByFlag,
				ReduceBySet:    cmd.Flags().Changed("reduce-by"),
			}
			if _, err := validateAdjustFlags(jira.WorklogOpAdd, adjustIn, nil); err != nil {
				return err
			}

			if _, err := profile.ParseJiraTarget(args[0]); err != nil {
				return err
			}

			comment, hasComment, err := readTextInput(commentFlag, cmd.Flags().Changed("comment"), commentFileFlag, false, "comment", a.rt.In)
			if err != nil {
				return err
			}

			// 2. Profile resolution & read_only check (0 HTTP on read_only).
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			// 3. Time-tracking config & config-aware duration re-evaluation.
			cfg, err := loadWorklogConfig(cmd.Context(), jc)
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			parsedTime, err := jira.ParseWorklogDuration(timeFlag, cfg, false)
			if err != nil {
				return wrapFlagError("--time", err)
			}
			adjust, err := validateAdjustFlags(jira.WorklogOpAdd, adjustIn, cfg)
			if err != nil {
				return err
			}

			// 4. Fetch issue summary/timetracking first, then worklogs + Myself for duplicate warnings.
			summary, tt, err := jc.GetIssueTimeTracking(cmd.Context(), target.Key)
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}

			var dupWarnings []string
			wlPage, wlErr := jc.GetIssueWorklogs(cmd.Context(), target.Key)
			if wlErr != nil {
				if !isDegradableDuplicateCheckError(cmd.Context(), wlErr) {
					return withAuthHint(wlErr, res.InstanceURL)
				}
				reason, _ := output.OneLine(wlErr.Error(), 200)
				dupWarnings = append(dupWarnings, fmt.Sprintf("duplicate check skipped: %s", reason))
			} else {
				me, meErr := jc.Myself(cmd.Context())
				if meErr != nil {
					meErr = withAuthHint(meErr, res.InstanceURL)
					if !isDegradableDuplicateCheckError(cmd.Context(), meErr) {
						return meErr
					}
					reason, _ := output.OneLine(meErr.Error(), 200)
					dupWarnings = append(dupWarnings, fmt.Sprintf("duplicate check skipped: %s", reason))
				} else {
					for _, dup := range jira.FindDuplicateWorklogs(wlPage.Worklogs, me, started, parsedTime) {
						dupWarnings = append(dupWarnings, formatDuplicateWorklogWarning(target.Key, dup))
					}
					if wlPage.Truncated {
						dupWarnings = append(dupWarnings, fmt.Sprintf(
							"duplicate check incomplete: Jira returned %d of %d worklogs",
							wlPage.Fetched, wlPage.ReportedTotal,
						))
					}
				}
			}

			// 5. Build preview & execute guarded write.
			est := jira.ComputeRemainingEstimate(jira.WorklogOpAdd, tt, adjust, 0, &parsedTime, cfg)

			var wikiWarnings []string
			if hasComment {
				wikiWarnings = safety.CheckJiraWikiWarnings(comment)
			}
			previewWarnings := make([]string, 0, len(wikiWarnings)+len(dupWarnings))
			previewWarnings = append(previewWarnings, wikiWarnings...)
			previewWarnings = append(previewWarnings, dupWarnings...)

			cleanSummary, _ := output.OneLine(summary, 0)
			op := fmt.Sprintf("add worklog to %s (%s)", target.Key, cleanSummary)
			if cleanSummary == "" {
				op = fmt.Sprintf("add worklog to %s", target.Key)
			}

			startedRFC3339 := started.Format(time.RFC3339)
			startedDisp := output.FormatTime(startedRFC3339)

			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "Time spent: %s\n", parsedTime.Raw)
			if startedDefaulted {
				fmt.Fprintf(&previewBody, "Started: %s (now; re-evaluated on --yes — pin with --started %q)\n", startedDisp, startedDisp)
			} else {
				fmt.Fprintf(&previewBody, "Started: %s\n", startedDisp)
			}
			if vis != nil {
				fmt.Fprintf(&previewBody, "Visibility: %s:%s\n", vis.Type, vis.Value)
			}
			previewBody.WriteString(formatRemainingLine(est, adjust))
			previewBody.WriteByte('\n')
			if adjust.Mode == "manual" && adjust.ReduceBy != "" {
				fmt.Fprintf(&previewBody, "Reduce by: %s\n", adjust.ReduceBy)
			}
			if hasComment {
				previewBody.WriteString(formatQuotedBody("Comment (Jira wiki markup)", comment))
			}

			var timeSpentSec *int64
			if parsedTime.KnownSeconds {
				v := parsedTime.Seconds
				timeSpentSec = &v
			}
			changes := map[string]any{
				"time_spent":               parsedTime.Raw,
				"time_spent_seconds":       timeSpentSec,
				"started":                  startedRFC3339,
				"started_defaulted":        startedDefaulted,
				"adjust_estimate":          adjust.Mode,
				"remaining_before":         est.BeforeDisplay,
				"remaining_before_seconds": est.BeforeSeconds,
				"remaining_after":          est.AfterDisplay,
				"remaining_after_seconds":  est.AfterSeconds,
			}
			if adjust.NewEstimate != "" {
				changes["new_estimate"] = adjust.NewEstimate
			}
			if adjust.ReduceBy != "" {
				changes["reduce_by"] = adjust.ReduceBy
			}
			if vis != nil {
				changes["visibility"] = fmt.Sprintf("%s:%s", vis.Type, vis.Value)
			}
			if hasComment {
				changes["comment"] = comment
				changes["comment_lines"] = commentLineCount(comment)
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira worklog add",
				Target:      target.Key,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target:    map[string]any{"issue": target.Key, "summary": summary},
					Changes:   changes,
					Warnings:  previewWarnings,
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), previewWarnings)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					if a.rt != nil && a.rt.Err != nil {
						for _, w := range dupWarnings {
							_, _ = fmt.Fprintf(a.rt.Err, "warning: %s\n", w)
						}
					}
					var commentPtr *string
					if hasComment {
						c := comment
						commentPtr = &c
					}
					details := map[string]any{
						"time_spent":      parsedTime.Raw,
						"started":         startedRFC3339,
						"adjust_estimate": adjust.Mode,
					}
					if parsedTime.KnownSeconds {
						details["time_spent_seconds"] = parsedTime.Seconds
					}
					if adjust.NewEstimate != "" {
						details["new_estimate"] = adjust.NewEstimate
					}
					if adjust.ReduceBy != "" {
						details["reduce_by"] = adjust.ReduceBy
					}
					if vis != nil {
						details["visibility"] = fmt.Sprintf("%s:%s", vis.Type, vis.Value)
					}
					created, err := jc.AddWorklog(cmd.Context(), target.Key, jira.AddWorklogInput{
						TimeSpent:  parsedTime.Raw,
						Started:    started,
						Comment:    commentPtr,
						Visibility: vis,
						Adjust:     adjust,
					})
					if err != nil {
						if isAmbiguousWorklogPostError(err) {
							err = appendErrorHint(err, fmt.Sprintf("check 'atlctl jira worklog list %s' before retrying to avoid duplicate worklogs", target.Key))
						}
						return nil, details, nil, err
					}

					resStarted := created.Started
					if resStarted == "" {
						resStarted = startedRFC3339
					}
					resTimeSpent := created.TimeSpent
					if resTimeSpent == "" {
						resTimeSpent = parsedTime.Raw
					}
					resTimeSpentSec := created.TimeSpentSeconds
					if resTimeSpentSec == 0 && parsedTime.KnownSeconds {
						resTimeSpentSec = parsedTime.Seconds
					}

					issueURL := fmt.Sprintf("%s/browse/%s", res.InstanceURL, target.Key)
					result := map[string]any{
						"id":                 created.ID,
						"issue":              target.Key,
						"url":                issueURL,
						"started":            resStarted,
						"time_spent":         resTimeSpent,
						"time_spent_seconds": resTimeSpentSec,
						"adjust_estimate":    adjust.Mode,
					}
					details["worklog_id"] = created.ID
					details["time_spent"] = resTimeSpent
					details["time_spent_seconds"] = resTimeSpentSec
					details["started"] = resStarted
					render := func() string {
						cleanID, _ := output.OneLine(created.ID, 0)
						cleanSpent, _ := output.OneLine(resTimeSpent, 0)
						cleanStarted, _ := output.OneLine(output.FormatTime(resStarted), 0)
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Added worklog %s to %s (%s, started %s)\n",
							cleanID, target.Key, cleanSpent, cleanStarted)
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

	cmd.Flags().StringVar(&timeFlag, "time", "", "Time spent duration using integer units, e.g. 30m, '1h 30m', 1d (required)")
	cmd.Flags().StringVar(&startedFlag, "started", "", "Worklog start date and time (e.g. '2026-12-24 10:00' or RFC 3339; defaults to now)")
	cmd.Flags().StringVar(&commentFlag, "comment", "", "Worklog comment text (Jira wiki markup)")
	cmd.Flags().StringVar(&commentFileFlag, "comment-file", "", "Read worklog comment text from FILE ('-' for stdin)")
	cmd.Flags().StringVar(&visFlag, "visibility", "", "Restrict worklog visibility (role:NAME or group:NAME)")
	cmd.Flags().StringVar(&adjustFlag, "adjust-estimate", "auto", "How to adjust remaining estimate: auto, leave, new, or manual")
	cmd.Flags().StringVar(&newEstFlag, "new-estimate", "", "New remaining estimate duration (requires --adjust-estimate new; allows 0m)")
	cmd.Flags().StringVar(&reduceByFlag, "reduce-by", "", "Duration to reduce remaining estimate by (requires --adjust-estimate manual)")
	return cmd
}

func loadWorklogConfig(ctx context.Context, jc *jira.Client) (*jira.TimeTrackingConfig, error) {
	cfg, err := jc.GetTimeTrackingConfig(ctx)
	if err != nil {
		if isDegradableConfigError(ctx, err) {
			return nil, nil
		}
		return nil, err
	}
	if cfg != nil && !cfg.Enabled {
		return nil, output.NewError(output.ExitError, "time_tracking_disabled",
			"time tracking is disabled on this Jira instance", "")
	}
	return cfg, nil
}

// isDegradableConfigError reports whether a worklog write may continue without /configuration:
// only non-auth HTTP 403/404/5xx or an unusable response body qualify.
func isDegradableConfigError(ctx context.Context, err error) bool {
	return hasLiveErrorCode(ctx, err, "forbidden", "not_found", "server_error", "invalid_json", "invalid_response")
}

// isDegradableDuplicateCheckError reports whether add may skip the duplicate check:
// any HTTP error that is neither an auth nor a network problem qualifies (HTTP 429 counts as network).
func isDegradableDuplicateCheckError(ctx context.Context, err error) bool {
	return isDegradableConfigError(ctx, err) || hasLiveErrorCode(ctx, err, "bad_request", "http_error")
}

// hasLiveErrorCode reports whether err is a CLIError with one of codes while ctx is still active.
func hasLiveErrorCode(ctx context.Context, err error, codes ...string) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var ce *output.CLIError
	return errors.As(err, &ce) && slices.Contains(codes, ce.Code)
}

func validateAdjustFlags(op jira.WorklogOp, in adjustFlagInput, cfg *jira.TimeTrackingConfig) (jira.AdjustEstimate, error) {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if !in.ModeSet {
		mode = "auto"
	}

	switch mode {
	case "auto", "leave", "new":
		// Allowed for all worklog write operations.
	case "manual":
		if op == jira.WorklogOpEdit {
			return jira.AdjustEstimate{}, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
				`--adjust-estimate "manual" is not supported when editing a worklog`,
				"use auto, leave, or new")
		}
	default:
		allowed := "auto, leave, new, or manual"
		if op == jira.WorklogOpEdit {
			allowed = "auto, leave, or new"
		}
		return jira.AdjustEstimate{}, output.NewError(output.ExitUsage, "invalid_adjust_estimate",
			fmt.Sprintf("invalid --adjust-estimate %q", in.Mode),
			fmt.Sprintf("use %s", allowed))
	}

	if in.NewEstimateSet && (!in.ModeSet || mode != "new") {
		return jira.AdjustEstimate{}, output.NewError(output.ExitUsage, "invalid_flag_combination",
			"--new-estimate requires --adjust-estimate new",
			"pass --adjust-estimate new alongside --new-estimate")
	}
	if mode == "new" && !in.NewEstimateSet {
		return jira.AdjustEstimate{}, output.NewError(output.ExitUsage, "invalid_flag_combination",
			"--adjust-estimate new requires --new-estimate",
			"pass --new-estimate DURATION (e.g. --new-estimate 2h or --new-estimate 0m)")
	}

	if in.ReduceBySet && (op != jira.WorklogOpAdd || !in.ModeSet || mode != "manual") {
		return jira.AdjustEstimate{}, output.NewError(output.ExitUsage, "invalid_flag_combination",
			"--reduce-by requires --adjust-estimate manual",
			"pass --adjust-estimate manual alongside --reduce-by")
	}
	if op == jira.WorklogOpAdd && mode == "manual" && !in.ReduceBySet {
		return jira.AdjustEstimate{}, output.NewError(output.ExitUsage, "invalid_flag_combination",
			"--adjust-estimate manual requires --reduce-by",
			"pass --reduce-by DURATION (e.g. --reduce-by 30m)")
	}

	if in.IncreaseBySet && (op != jira.WorklogOpDelete || !in.ModeSet || mode != "manual") {
		return jira.AdjustEstimate{}, output.NewError(output.ExitUsage, "invalid_flag_combination",
			"--increase-by requires --adjust-estimate manual",
			"pass --adjust-estimate manual alongside --increase-by")
	}
	if op == jira.WorklogOpDelete && mode == "manual" && !in.IncreaseBySet {
		return jira.AdjustEstimate{}, output.NewError(output.ExitUsage, "invalid_flag_combination",
			"--adjust-estimate manual requires --increase-by",
			"pass --increase-by DURATION (e.g. --increase-by 30m)")
	}

	res := jira.AdjustEstimate{Mode: mode}
	if mode == "new" {
		parsed, err := jira.ParseWorklogDuration(in.NewEstimate, cfg, true)
		if err != nil {
			return jira.AdjustEstimate{}, wrapFlagError("--new-estimate", err)
		}
		res.NewEstimate = parsed.Raw
		res.NewEstimateParsed = &parsed
	}
	if mode == "manual" && op == jira.WorklogOpAdd {
		parsed, err := jira.ParseWorklogDuration(in.ReduceBy, cfg, false)
		if err != nil {
			return jira.AdjustEstimate{}, wrapFlagError("--reduce-by", err)
		}
		res.ReduceBy = parsed.Raw
		res.ReduceByParsed = &parsed
	}
	if mode == "manual" && op == jira.WorklogOpDelete {
		parsed, err := jira.ParseWorklogDuration(in.IncreaseBy, cfg, false)
		if err != nil {
			return jira.AdjustEstimate{}, wrapFlagError("--increase-by", err)
		}
		res.IncreaseBy = parsed.Raw
		res.IncreaseByParsed = &parsed
	}
	return res, nil
}

func formatRemainingLine(est jira.EstimatePreview, adjust jira.AdjustEstimate) string {
	mode := adjust.Mode
	if mode == "" {
		mode = "auto"
	}
	if est.Unchanged {
		return fmt.Sprintf("Remaining estimate: %s (unchanged, adjust: %s)", est.BeforeDisplay, mode)
	}
	return fmt.Sprintf("Remaining estimate: %s -> %s (adjust: %s)", est.BeforeDisplay, est.AfterDisplay, mode)
}

func appendErrorHint(err error, extra string) error {
	extra = strings.TrimSpace(extra)
	if err == nil || extra == "" {
		return err
	}
	var ce *output.CLIError
	if !errors.As(err, &ce) {
		return output.WrapError(output.ExitError, "error", err.Error(), extra, err)
	}
	clone := *ce
	if strings.TrimSpace(clone.Hint) == "" {
		clone.Hint = extra
	} else if !strings.Contains(clone.Hint, extra) {
		clone.Hint = strings.TrimRight(clone.Hint, "; ") + "; " + extra
	}
	return &clone
}

func isAmbiguousWorklogPostError(err error) bool {
	if err == nil {
		return false
	}
	var ce *output.CLIError
	if !errors.As(err, &ce) {
		return false
	}
	return ce.ExitCode == output.ExitNetwork || ce.Code == "invalid_json" || ce.Code == "invalid_response"
}

func wrapFlagError(flagName string, err error) error {
	if err == nil {
		return nil
	}
	var ce *output.CLIError
	if !errors.As(err, &ce) {
		return err
	}
	clone := *ce
	clone.Message = fmt.Sprintf("%s: %s", flagName, clone.Message)
	return &clone
}

func formatDuplicateWorklogWarning(issueKey string, dup jira.Worklog) string {
	spent, _ := output.OneLine(dup.TimeSpent, 0)
	if spent == "" {
		spent = jira.FormatDurationHM(dup.TimeSpentSeconds)
	}
	id, _ := output.OneLine(dup.ID, 0)
	return fmt.Sprintf("possible duplicate: you already logged %s on %s at %s (worklog %s)",
		spent, issueKey, output.FormatTime(dup.Started), id)
}

func commentLineCount(comment string) int {
	norm := strings.ReplaceAll(comment, "\r\n", "\n")
	return len(strings.Split(strings.TrimSuffix(norm, "\n"), "\n"))
}

func normalizeWorklogNotFound(err error, issueKey, worklogID string) error {
	if err == nil {
		return nil
	}
	var ce *output.CLIError
	if errors.As(err, &ce) && ce.ExitCode == output.ExitNotFound {
		return output.WrapError(
			output.ExitNotFound,
			"not_found",
			fmt.Sprintf("worklog %s not found on %s", worklogID, issueKey),
			fmt.Sprintf("list worklogs with 'atlctl jira worklog list %s'", issueKey),
			err,
		)
	}
	return err
}

func newJiraWorklogEditCmd(a *app) *cobra.Command {
	var (
		timeFlag        string
		startedFlag     string
		commentFlag     string
		commentFileFlag string
		visFlag         string
		adjustFlag      string
		newEstFlag      string
	)

	cmd := &cobra.Command{
		Use:     "edit TARGET WORKLOG_ID",
		Short:   "Edit your own Jira worklog (preview unless --yes)",
		Long:    "Edit WORKLOG_ID on TARGET via PUT /rest/api/2/issue/{key}/worklog/{id}. Enforces ownership: only worklogs authored by the authenticated user can be edited (exit 5 otherwise). When --time is not changed and --adjust-estimate is not explicitly passed, sends adjustEstimate=leave so remaining estimate stays untouched. Preserves existing visibility when --visibility is omitted. Without --yes, prints a preview (including unified comment diff and Jira wiki warnings) and exits with code 10.",
		Example: "  atlctl jira worklog edit PROJ-123 10421 --time '1h 30m'\n  atlctl jira worklog edit PROJ-123 10421 --comment 'Updated root-cause note.' --yes\n  atlctl jira worklog edit PROJ-123 10421 --time 2h --adjust-estimate new --new-estimate 1h --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			// 1. Local validation (strictly 0 HTTP calls and before reading stdin/files).
			worklogID, err := jira.ValidateWorklogID(args[1])
			if err != nil {
				return err
			}

			timeSet := cmd.Flags().Changed("time")
			startedSet := cmd.Flags().Changed("started")
			commentSet := cmd.Flags().Changed("comment")
			commentFileSet := cmd.Flags().Changed("comment-file")
			visSet := cmd.Flags().Changed("visibility")

			if timeSet {
				if _, err := jira.ParseWorklogDuration(timeFlag, nil, false); err != nil {
					return wrapFlagError("--time", err)
				}
			}

			var parsedStarted time.Time
			if startedSet {
				parsedStarted, err = jira.ParseWorklogStarted(startedFlag, a.now().Location())
				if err != nil {
					return wrapFlagError("--started", err)
				}
			}

			if commentSet && commentFileSet {
				return output.NewError(output.ExitUsage, "conflicting_flags",
					"--comment and --comment-file are mutually exclusive", "")
			}
			if commentFileSet && strings.TrimSpace(commentFileFlag) == "" {
				return output.NewError(output.ExitUsage, "invalid_file_path",
					"--comment-file cannot be empty", "")
			}

			var vis *jira.Visibility
			if visSet {
				if strings.TrimSpace(visFlag) == "" {
					return output.NewError(output.ExitUsage, "invalid_visibility",
						"--visibility cannot be empty (expected role:NAME or group:NAME)", "")
				}
				vis, err = jira.ParseVisibility(visFlag)
				if err != nil {
					return err
				}
			}

			adjustIn := adjustFlagInput{
				Mode:           adjustFlag,
				ModeSet:        cmd.Flags().Changed("adjust-estimate"),
				NewEstimate:    newEstFlag,
				NewEstimateSet: cmd.Flags().Changed("new-estimate"),
			}
			if _, err := validateAdjustFlags(jira.WorklogOpEdit, adjustIn, nil); err != nil {
				return err
			}

			if !timeSet && !startedSet && !commentSet && !commentFileSet && !visSet {
				return output.NewError(output.ExitUsage, "no_changes",
					"nothing to update: specify at least one of --time, --started, --comment, --comment-file, or --visibility", "")
			}

			if _, err := profile.ParseJiraTarget(args[0]); err != nil {
				return err
			}

			comment, hasComment, err := readTextInput(commentFlag, commentSet, commentFileFlag, false, "comment", a.rt.In)
			if err != nil {
				return err
			}

			// 2. Profile resolution & read_only check (0 HTTP on read_only).
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			// 3. Time-tracking config & config-aware duration re-evaluation.
			cfg, err := loadWorklogConfig(cmd.Context(), jc)
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			var parsedTime jira.ParsedDuration
			if timeSet {
				parsedTime, err = jira.ParseWorklogDuration(timeFlag, cfg, false)
				if err != nil {
					return wrapFlagError("--time", err)
				}
			}
			adjust, err := validateAdjustFlags(jira.WorklogOpEdit, adjustIn, cfg)
			if err != nil {
				return err
			}

			// 4. Fetch issue summary/timetracking, worklog, and current user; enforce ownership BEFORE no-op check.
			summary, tt, err := jc.GetIssueTimeTracking(cmd.Context(), target.Key)
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			existing, err := jc.GetWorklog(cmd.Context(), target.Key, worklogID)
			if err != nil {
				return withAuthHint(normalizeWorklogNotFound(err, target.Key, worklogID), res.InstanceURL)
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
			if err := safety.CheckOwnerAction("edit", "worklog", worklogID, authorUser, authorKey, me.Username, me.Key); err != nil {
				return err
			}

			// 5. Compare fields and detect no-op.
			timeChanged := false
			if timeSet {
				if parsedTime.KnownSeconds {
					timeChanged = parsedTime.Seconds != existing.TimeSpentSeconds
				} else {
					timeChanged = parsedTime.Raw != jira.CanonicalizeDuration(existing.TimeSpent)
				}
			}

			existingStarted, existingOK := existing.StartedTime()
			startedChanged := startedSet && (!existingOK || !parsedStarted.Truncate(time.Second).Equal(existingStarted.Truncate(time.Second)))

			commentChanged := hasComment && (strings.TrimSuffix(comment, "\n") != strings.TrimSuffix(strings.ReplaceAll(existing.Comment, "\r\n", "\n"), "\n"))

			visChanged := visSet && (existing.Visibility == nil ||
				!strings.EqualFold(existing.Visibility.Type, vis.Type) ||
				existing.Visibility.Value != vis.Value)

			var updatedFields []string
			if timeChanged {
				updatedFields = append(updatedFields, "time_spent")
			}
			if startedChanged {
				updatedFields = append(updatedFields, "started")
			}
			if commentChanged {
				updatedFields = append(updatedFields, "comment")
			}
			if visChanged {
				updatedFields = append(updatedFields, "visibility")
			}

			cleanSummary, _ := output.OneLine(summary, 0)
			op := fmt.Sprintf("edit worklog %s on %s (%s)", worklogID, target.Key, cleanSummary)
			if cleanSummary == "" {
				op = fmt.Sprintf("edit worklog %s on %s", worklogID, target.Key)
			}
			previewTarget := map[string]any{
				"issue":      target.Key,
				"summary":    summary,
				"worklog_id": worklogID,
				"author":     authorUser,
			}

			if len(updatedFields) == 0 {
				if adjustIn.ModeSet && adjust.Mode == "new" {
					return output.NewError(output.ExitUsage, "no_changes",
						"no worklog fields changed; cannot apply --adjust-estimate new without changing a worklog field",
						"change a worklog field or use 'atlctl jira issue update' to adjust remaining estimate")
				}
				w := a.writer()
				if w.JSON {
					return w.WriteJSON(res.ProfileName, res.InstanceURL, safety.WriteResult{
						Operation: op,
						Target:    previewTarget,
						Result:    map[string]any{"changed": false, "id": worklogID, "issue": target.Key},
						Journal:   false,
					})
				}
				return w.WriteText(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
					fmt.Sprintf("No changes: worklog %s on %s already has these values\n", worklogID, target.Key))
			}

			effectiveVis := existing.Visibility
			if visSet {
				effectiveVis = vis
			}
			effectiveAdjust := adjust
			if !timeChanged && !adjustIn.ModeSet {
				effectiveAdjust.Mode = "leave"
			}

			// 6. Build preview & execute guarded write.
			var newSpentPtr *jira.ParsedDuration
			if timeChanged {
				newSpentPtr = &parsedTime
			}
			est := jira.ComputeRemainingEstimate(jira.WorklogOpEdit, tt, effectiveAdjust, existing.TimeSpentSeconds, newSpentPtr, cfg)

			var (
				diffText string
				added    int
				removed  int
				warnings []string
			)
			if commentChanged {
				diffText, added, removed, _ = safety.UnifiedDiff("current", "new", existing.Comment, comment, safety.DefaultDiffMaxLines)
				if comment != "" {
					warnings = safety.CheckJiraWikiWarnings(comment)
				}
			}
			if warnings == nil {
				warnings = []string{}
			}

			oldSpentRaw := existing.TimeSpent
			if oldSpentRaw == "" && existing.TimeSpentSeconds > 0 {
				oldSpentRaw = jira.FormatDurationHM(existing.TimeSpentSeconds)
			}

			var previewBody strings.Builder
			if timeChanged {
				cleanOldSpent, _ := output.OneLine(oldSpentRaw, 0)
				if cleanOldSpent == "" {
					cleanOldSpent = "—"
				}
				fmt.Fprintf(&previewBody, "Time spent: %s -> %s\n", cleanOldSpent, parsedTime.Raw)
			}
			if startedChanged {
				cleanOldStarted, _ := output.OneLine(output.FormatTime(existing.Started), 0)
				if cleanOldStarted == "" {
					cleanOldStarted = "—"
				}
				newStartedRFC3339 := parsedStarted.Format(time.RFC3339)
				newStartedDisp := output.FormatTime(newStartedRFC3339)
				// Minute precision would hide a shift of seconds; fall back to RFC 3339.
				if cleanOldStarted == newStartedDisp {
					cleanOldStarted, _ = output.OneLine(existing.Started, 0)
					newStartedDisp = newStartedRFC3339
				}
				fmt.Fprintf(&previewBody, "Started: %s -> %s\n", cleanOldStarted, newStartedDisp)
			}
			if visChanged {
				newVisType, _ := output.OneLine(effectiveVis.Type, 0)
				newVisVal, _ := output.OneLine(effectiveVis.Value, 0)
				if existing.Visibility != nil {
					oldVisType, _ := output.OneLine(existing.Visibility.Type, 0)
					oldVisVal, _ := output.OneLine(existing.Visibility.Value, 0)
					fmt.Fprintf(&previewBody, "Visibility: %s:%s -> %s:%s\n", oldVisType, oldVisVal, newVisType, newVisVal)
				} else {
					fmt.Fprintf(&previewBody, "Visibility: none -> %s:%s\n", newVisType, newVisVal)
				}
			} else if effectiveVis != nil {
				keptVisType, _ := output.OneLine(effectiveVis.Type, 0)
				keptVisVal, _ := output.OneLine(effectiveVis.Value, 0)
				fmt.Fprintf(&previewBody, "Visibility: %s:%s (kept)\n", keptVisType, keptVisVal)
			}
			previewBody.WriteString(formatRemainingLine(est, effectiveAdjust))
			previewBody.WriteByte('\n')
			if commentChanged {
				previewBody.WriteString(diffText)
			}

			changes := map[string]any{
				"updated_fields":           updatedFields,
				"adjust_estimate":          effectiveAdjust.Mode,
				"remaining_before":         est.BeforeDisplay,
				"remaining_before_seconds": est.BeforeSeconds,
				"remaining_after":          est.AfterDisplay,
				"remaining_after_seconds":  est.AfterSeconds,
			}
			if effectiveAdjust.NewEstimate != "" {
				changes["new_estimate"] = effectiveAdjust.NewEstimate
			}
			if timeChanged {
				changes["time_spent_before"] = oldSpentRaw
				changes["time_spent_after"] = parsedTime.Raw
			}
			if startedChanged {
				changes["started_before"] = existing.Started
				changes["started_after"] = parsedStarted.Format(time.RFC3339)
			}
			if visChanged {
				var visBefore any
				if existing.Visibility != nil {
					visBefore = fmt.Sprintf("%s:%s", existing.Visibility.Type, existing.Visibility.Value)
				}
				changes["visibility_before"] = visBefore
				changes["visibility_after"] = fmt.Sprintf("%s:%s", effectiveVis.Type, effectiveVis.Value)
			} else if effectiveVis != nil {
				changes["visibility"] = fmt.Sprintf("%s:%s", effectiveVis.Type, effectiveVis.Value)
			}
			if commentChanged {
				changes["diff"] = diffText
				changes["added_lines"] = added
				changes["removed_lines"] = removed
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira worklog edit",
				Target:      target.Key + "/" + worklogID,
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
					in := jira.EditWorklogInput{
						Visibility: effectiveVis,
						Adjust:     effectiveAdjust,
					}
					if timeChanged {
						ts := parsedTime.Raw
						in.TimeSpent = &ts
					}
					if startedChanged {
						st := parsedStarted
						in.Started = &st
					}
					if commentChanged {
						c := comment
						in.Comment = &c
					}

					details := map[string]any{
						"worklog_id":      worklogID,
						"updated_fields":  updatedFields,
						"adjust_estimate": effectiveAdjust.Mode,
					}
					if timeChanged {
						details["time_spent"] = parsedTime.Raw
						if parsedTime.KnownSeconds {
							details["time_spent_seconds"] = parsedTime.Seconds
						}
					}
					if effectiveAdjust.NewEstimate != "" {
						details["new_estimate"] = effectiveAdjust.NewEstimate
					}
					if effectiveVis != nil {
						details["visibility"] = fmt.Sprintf("%s:%s", effectiveVis.Type, effectiveVis.Value)
					}

					updated, err := jc.EditWorklog(cmd.Context(), target.Key, worklogID, in)
					if err != nil {
						return nil, details, nil, normalizeWorklogNotFound(err, target.Key, worklogID)
					}

					resStarted := updated.Started
					if resStarted == "" {
						if startedChanged {
							resStarted = parsedStarted.Format(time.RFC3339)
						} else {
							resStarted = existing.Started
						}
					}
					resTimeSpent := updated.TimeSpent
					if resTimeSpent == "" {
						if timeChanged {
							resTimeSpent = parsedTime.Raw
						} else {
							resTimeSpent = oldSpentRaw
						}
					}
					resTimeSpentSec := updated.TimeSpentSeconds
					if resTimeSpentSec == 0 {
						if timeChanged && parsedTime.KnownSeconds {
							resTimeSpentSec = parsedTime.Seconds
						} else if !timeChanged {
							resTimeSpentSec = existing.TimeSpentSeconds
						}
					}

					issueURL := fmt.Sprintf("%s/browse/%s", res.InstanceURL, target.Key)
					result := map[string]any{
						"id":                 updated.ID,
						"issue":              target.Key,
						"url":                issueURL,
						"started":            resStarted,
						"time_spent":         resTimeSpent,
						"time_spent_seconds": resTimeSpentSec,
						"updated_fields":     updatedFields,
						"adjust_estimate":    effectiveAdjust.Mode,
					}
					details["worklog_id"] = updated.ID
					if timeChanged {
						details["time_spent"] = resTimeSpent
						details["time_spent_seconds"] = resTimeSpentSec
					}
					render := func() string {
						cleanID, _ := output.OneLine(updated.ID, 0)
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Updated worklog %s on %s (%s)\n",
							cleanID, target.Key, strings.Join(updatedFields, ", "))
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

	cmd.Flags().StringVar(&timeFlag, "time", "", "New time spent duration using integer units, e.g. 30m, '1h 30m', 1d")
	cmd.Flags().StringVar(&startedFlag, "started", "", "New worklog start date and time (e.g. '2026-12-24 10:00' or RFC 3339)")
	cmd.Flags().StringVar(&commentFlag, "comment", "", "New worklog comment text (Jira wiki markup; pass '' to clear)")
	cmd.Flags().StringVar(&commentFileFlag, "comment-file", "", "Read new worklog comment text from FILE ('-' for stdin)")
	cmd.Flags().StringVar(&visFlag, "visibility", "", "Restrict worklog visibility (role:NAME or group:NAME)")
	cmd.Flags().StringVar(&adjustFlag, "adjust-estimate", "auto", "How to adjust remaining estimate: auto, leave, or new")
	cmd.Flags().StringVar(&newEstFlag, "new-estimate", "", "New remaining estimate duration (requires --adjust-estimate new; allows 0m)")
	return cmd
}

func newJiraWorklogDeleteCmd(a *app) *cobra.Command {
	var (
		adjustFlag     string
		newEstFlag     string
		increaseByFlag string
	)

	cmd := &cobra.Command{
		Use:     "delete TARGET WORKLOG_ID",
		Short:   "Delete your own Jira worklog (preview unless --yes)",
		Long:    "Delete WORKLOG_ID on TARGET via DELETE /rest/api/2/issue/{key}/worklog/{id}. Enforces ownership: only worklogs authored by the authenticated user can be deleted (exit 5 otherwise). Without --yes, prints a preview with remaining-estimate impact and exits with code 10.",
		Example: "  atlctl jira worklog delete PROJ-123 10421\n  atlctl jira worklog delete PROJ-123 10421 --yes\n  atlctl jira worklog delete PROJ-123 10421 --adjust-estimate manual --increase-by 30m --yes",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			// 1. Local validation (strictly 0 HTTP calls).
			worklogID, err := jira.ValidateWorklogID(args[1])
			if err != nil {
				return err
			}

			adjustIn := adjustFlagInput{
				Mode:           adjustFlag,
				ModeSet:        cmd.Flags().Changed("adjust-estimate"),
				NewEstimate:    newEstFlag,
				NewEstimateSet: cmd.Flags().Changed("new-estimate"),
				IncreaseBy:     increaseByFlag,
				IncreaseBySet:  cmd.Flags().Changed("increase-by"),
			}
			if _, err := validateAdjustFlags(jira.WorklogOpDelete, adjustIn, nil); err != nil {
				return err
			}

			if _, err := profile.ParseJiraTarget(args[0]); err != nil {
				return err
			}

			// 2. Profile resolution & read_only check (0 HTTP on read_only).
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			// 3. Time-tracking config & config-aware duration re-evaluation.
			cfg, err := loadWorklogConfig(cmd.Context(), jc)
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			adjust, err := validateAdjustFlags(jira.WorklogOpDelete, adjustIn, cfg)
			if err != nil {
				return err
			}

			// 4. Fetch issue summary/timetracking, worklog, and current user; enforce ownership.
			summary, tt, err := jc.GetIssueTimeTracking(cmd.Context(), target.Key)
			if err != nil {
				return withAuthHint(err, res.InstanceURL)
			}
			existing, err := jc.GetWorklog(cmd.Context(), target.Key, worklogID)
			if err != nil {
				return withAuthHint(normalizeWorklogNotFound(err, target.Key, worklogID), res.InstanceURL)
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
			if err := safety.CheckOwnerAction("delete", "worklog", worklogID, authorUser, authorKey, me.Username, me.Key); err != nil {
				return err
			}

			// 5. Build preview & execute guarded write.
			est := jira.ComputeRemainingEstimate(jira.WorklogOpDelete, tt, adjust, existing.TimeSpentSeconds, nil, cfg)

			cleanSummary, _ := output.OneLine(summary, 0)
			op := fmt.Sprintf("delete worklog %s on %s (%s)", worklogID, target.Key, cleanSummary)
			if cleanSummary == "" {
				op = fmt.Sprintf("delete worklog %s on %s", worklogID, target.Key)
			}

			resTimeSpent := existing.TimeSpent
			if resTimeSpent == "" && existing.TimeSpentSeconds > 0 {
				resTimeSpent = jira.FormatDurationHM(existing.TimeSpentSeconds)
			}

			cleanID, _ := output.OneLine(existing.ID, 0)
			if cleanID == "" {
				cleanID = worklogID
			}
			cleanAuthor, _ := output.OneLine(formatJiraUser(existing.Author), 0)
			cleanStarted, _ := output.OneLine(output.FormatTime(existing.Started), 0)
			if cleanStarted == "" {
				cleanStarted = "—"
			}
			cleanSpent, _ := output.OneLine(resTimeSpent, 0)
			if cleanSpent == "" {
				cleanSpent = "—"
			}

			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "ID: %s | Author: %s | Started: %s\n", cleanID, cleanAuthor, cleanStarted)
			fmt.Fprintf(&previewBody, "Time spent: %s\n", cleanSpent)
			if existing.Visibility != nil {
				cleanVisType, _ := output.OneLine(existing.Visibility.Type, 0)
				cleanVisVal, _ := output.OneLine(existing.Visibility.Value, 0)
				fmt.Fprintf(&previewBody, "Visibility: %s:%s\n", cleanVisType, cleanVisVal)
			}
			previewBody.WriteString(formatRemainingLine(est, adjust))
			previewBody.WriteByte('\n')
			if adjust.Mode == "manual" && adjust.IncreaseBy != "" {
				fmt.Fprintf(&previewBody, "Increase by: %s\n", adjust.IncreaseBy)
			}
			if existing.Comment != "" {
				previewBody.WriteString(formatQuotedBody("Comment", existing.Comment))
			}

			changes := map[string]any{
				"time_spent":               resTimeSpent,
				"time_spent_seconds":       existing.TimeSpentSeconds,
				"started":                  existing.Started,
				"adjust_estimate":          adjust.Mode,
				"remaining_before":         est.BeforeDisplay,
				"remaining_before_seconds": est.BeforeSeconds,
				"remaining_after":          est.AfterDisplay,
				"remaining_after_seconds":  est.AfterSeconds,
			}
			if adjust.NewEstimate != "" {
				changes["new_estimate"] = adjust.NewEstimate
			}
			if adjust.IncreaseBy != "" {
				changes["increase_by"] = adjust.IncreaseBy
			}
			if existing.Visibility != nil {
				changes["visibility"] = fmt.Sprintf("%s:%s", existing.Visibility.Type, existing.Visibility.Value)
			}
			if existing.Comment != "" {
				changes["comment"] = existing.Comment
			}

			return safety.ExecuteWrite(safety.WriteRequest{
				Profile:     res.ProfileName,
				InstanceURL: res.InstanceURL,
				Command:     "jira worklog delete",
				Target:      target.Key + "/" + worklogID,
				Instance:    res.Instance,
				Yes:         a.flags.Yes,
				Preview: output.PreviewData{
					Operation: op,
					Target: map[string]any{
						"issue":      target.Key,
						"summary":    summary,
						"worklog_id": worklogID,
						"author":     authorUser,
					},
					Changes:  changes,
					Warnings: []string{},
				},
				RenderPreview: func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				Execute: func() (any, map[string]any, func() string, error) {
					details := map[string]any{
						"worklog_id":         worklogID,
						"time_spent":         resTimeSpent,
						"time_spent_seconds": existing.TimeSpentSeconds,
						"adjust_estimate":    adjust.Mode,
					}
					if adjust.NewEstimate != "" {
						details["new_estimate"] = adjust.NewEstimate
					}
					if adjust.IncreaseBy != "" {
						details["increase_by"] = adjust.IncreaseBy
					}
					if err := jc.DeleteWorklog(cmd.Context(), target.Key, worklogID, jira.DeleteWorklogInput{
						Adjust: adjust,
					}); err != nil {
						return nil, details, nil, normalizeWorklogNotFound(err, target.Key, worklogID)
					}
					result := map[string]any{
						"deleted":         true,
						"issue":           target.Key,
						"worklog_id":      worklogID,
						"adjust_estimate": adjust.Mode,
					}
					render := func() string {
						return output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\n" +
							fmt.Sprintf("Deleted worklog %s from %s\n", worklogID, target.Key)
					}
					return result, details, render, nil
				},
				CWD:     a.cwd(),
				Writer:  a.writer(),
				Journal: a.journal(),
			})
		},
	}

	cmd.Flags().StringVar(&adjustFlag, "adjust-estimate", "auto", "How to adjust remaining estimate: auto, leave, new, or manual")
	cmd.Flags().StringVar(&newEstFlag, "new-estimate", "", "New remaining estimate duration (requires --adjust-estimate new; allows 0m)")
	cmd.Flags().StringVar(&increaseByFlag, "increase-by", "", "Duration to increase remaining estimate by (requires --adjust-estimate manual)")
	return cmd
}
