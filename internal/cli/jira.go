package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/attach"
	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
)

func newJiraCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "jira",
		Short: "Read and manage Jira Data Center issues, searches, comments, worklogs, and attachments",
		Long:  "Interact with Jira Data Center REST API v2: inspect issues, read issue change history, list worklogs, run JQL searches, list or download attachments, and create, update, delete, or transition issues, manage comments, worklogs, and links, and upload or delete attachments (write commands preview changes unless --yes is passed). Target issues by key (PROJ-123) or full Jira URL.",
	}
	issueCmd := &cobra.Command{
		Use:   "issue",
		Short: "Work with Jira issues",
		Long:  "Read, create, update, delete, and transition Jira Data Center issues including metadata, custom fields, links, attachments, comments, and change history.",
	}
	issueCmd.AddCommand(
		newJiraIssueGetCmd(a),
		newJiraIssueHistoryCmd(a),
		newJiraIssueTransitionsCmd(a),
		newJiraIssueCreateCmd(a),
		newJiraIssueUpdateCmd(a),
		newJiraIssueDeleteCmd(a),
		newJiraIssueTransitionCmd(a),
	)

	commentCmd := &cobra.Command{
		Use:   "comment",
		Short: "Read and manage Jira issue comments",
		Long:  "Fetch, add, edit, or delete comments on Jira Data Center issues.",
	}
	commentCmd.AddCommand(
		newJiraCommentGetCmd(a),
		newJiraCommentAddCmd(a),
		newJiraCommentEditCmd(a),
		newJiraCommentDeleteCmd(a),
	)

	projectCmd := &cobra.Command{
		Use:   "project",
		Short: "Inspect Jira project metadata and components",
		Long:  "Inspect Jira project issue types, create fields, and components.",
	}
	projectCmd.AddCommand(
		newJiraProjectMetaCmd(a),
		newJiraProjectComponentsCmd(a),
	)

	fieldCmd := &cobra.Command{
		Use:   "field",
		Short: "Search Jira fields and inspect allowed values",
		Long:  "Search Jira fields by name or ID and inspect allowed values for create/edit operations.",
	}
	fieldCmd.AddCommand(
		newJiraFieldSearchCmd(a),
		newJiraFieldOptionsCmd(a),
	)

	linkCmd := &cobra.Command{
		Use:   "link",
		Short: "Inspect Jira link types and link issues",
		Long:  "List configured Jira issue link types and create links between issues.",
	}
	linkCmd.AddCommand(
		newJiraLinkTypesCmd(a),
		newJiraLinkCreateCmd(a),
	)

	userCmd := &cobra.Command{
		Use:   "user",
		Short: "Search Jira Data Center users",
		Long:  "Search Jira Data Center users by username or display name, globally or assignable to a project/issue.",
	}
	userCmd.AddCommand(newJiraUserSearchCmd(a))

	attachCmd := &cobra.Command{
		Use:   "attachment",
		Short: "List, download, upload, and delete Jira issue attachments",
		Long:  "Inspect attachment metadata, stream attachments to disk, or upload and delete attachments.",
	}
	attachCmd.AddCommand(
		newJiraAttachmentListCmd(a),
		newJiraAttachmentDownloadCmd(a),
		newJiraAttachmentUploadCmd(a),
		newJiraAttachmentDeleteCmd(a),
	)

	cmd.AddCommand(
		issueCmd,
		commentCmd,
		newJiraWorklogCmd(a),
		projectCmd,
		fieldCmd,
		linkCmd,
		userCmd,
		newJiraSearchCmd(a),
		attachCmd,
	)
	return cmd
}

func (a *app) resolveJira(ctx context.Context, rawTarget, projectKey string) (profile.Resolved, *jira.Client, profile.JiraTarget, error) {
	var target profile.JiraTarget
	var err error
	if rawTarget != "" {
		target, err = profile.ParseJiraTarget(rawTarget)
		if err != nil {
			return profile.Resolved{}, nil, target, err
		}
		if projectKey == "" {
			projectKey = target.ProjectKey
		}
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return profile.Resolved{}, nil, target, err
	}
	res, err := a.newResolver(cfg).Resolve(ctx, profile.ResolveRequest{
		Product:         profile.ProductJira,
		ExplicitProfile: a.effectiveProfile(),
		TargetURL:       target.RawURL,
		ProjectKey:      projectKey,
		CWD:             a.cwd(),
	})
	if err != nil {
		return profile.Resolved{}, nil, target, err
	}
	a.logDebugResolved(res)
	if err := profile.RequireToken(res); err != nil {
		return profile.Resolved{}, nil, target, err
	}
	hc, err := a.newHTTPClient(res.InstanceURL, res.Instance)
	if err != nil {
		return profile.Resolved{}, nil, target, err
	}
	return res, jira.New(hc), target, nil
}

func newJiraIssueGetCmd(a *app) *cobra.Command {
	var fieldsFlag string
	var allFields bool
	var commentsFlag string

	cmd := &cobra.Command{
		Use:     "get TARGET",
		Short:   "Fetch a Jira issue with fields, links, attachments, and comments",
		Long:    "Fetch a Jira issue by key (PROJ-123) or URL, including standard fields, subtasks, issue/remote links, attachments, description, and latest comments (default last 100; use --comments 0 or --comments all). Supports --fields/--all-fields, --json, and -o FILE.",
		Example: "  atlctl jira issue get PROJ-123\n  atlctl jira issue get https://jira.example.com/browse/PROJ-123 --comments all\n  atlctl jira issue get PROJ-123 --fields \"Epic Link,customfield_10100\" --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			commentLimit, allComments, err := parseCommentsFlag(commentsFlag)
			if err != nil {
				return err
			}
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			extraFields := splitCSV(fieldsFlag)
			issue, err := jc.GetIssue(cmd.Context(), target.Key, jira.GetIssueOptions{
				ExtraFields:  extraFields,
				AllFields:    allFields,
				CommentLimit: commentLimit,
				AllComments:  allComments,
			})
			if err != nil {
				return withHint(err, "use 'atlctl jira field search' to find exact field names or IDs", "unknown_field")
			}
			if issue.RemoteLinksError != "" && a.rt != nil && a.rt.Err != nil {
				issueKey := issue.Key
				if issueKey == "" {
					issueKey = target.Key
				}
				_, _ = fmt.Fprintf(a.rt.Err, "warning: could not fetch remote links for %s: %s\n", issueKey, issue.RemoteLinksError)
			}

			compactCustom := allFields && len(extraFields) == 0
			w := a.writer()
			if a.flags.Output != "" {
				var content string
				if w.JSON {
					b, merr := output.MarshalEnvelopeIndented(res.ProfileName, res.InstanceURL, issue)
					if merr != nil {
						return merr
					}
					content = string(b)
				} else {
					content = formatIssueText(res, issue, compactCustom)
				}
				return w.WriteToFile(a.flags.Output, content, res.ProfileName, res.InstanceURL)
			}
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, issue)
			}
			return w.WriteText(formatIssueText(res, issue, compactCustom))
		},
	}
	cmd.Flags().StringVar(&fieldsFlag, "fields", "", "Comma-separated extra field names or IDs")
	cmd.Flags().BoolVar(&allFields, "all-fields", false, "Include all non-empty custom fields")
	cmd.Flags().StringVar(&commentsFlag, "comments", "100", "Number of latest comments to show, 0 for none, or 'all'")
	return cmd
}

func parseCommentsFlag(raw string) (int, bool, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return 100, false, nil
	}
	if v == "all" {
		return 0, true, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, false, output.NewError(output.ExitUsage, "invalid_comments_flag",
			fmt.Sprintf("invalid --comments value %q (expected non-negative integer or 'all')", raw), "")
	}
	return n, false, nil
}

func formatIssueText(res profile.Resolved, issue *jira.Issue, compactCustom bool) string {
	var b strings.Builder
	b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
	b.WriteByte('\n')
	fmt.Fprintf(&b, "%s: %s\n", issue.Key, issue.Summary)

	resolution := "—"
	if issue.Resolution != nil && *issue.Resolution != "" {
		resolution = *issue.Resolution
	}
	priority := issue.Priority
	if priority == "" {
		priority = "—"
	}
	fmt.Fprintf(&b, "Type: %s | Status: %s | Priority: %s | Resolution: %s\n",
		issue.Type, issue.Status, priority, resolution)
	fmt.Fprintf(&b, "Assignee: %s | Reporter: %s\n",
		formatJiraUser(issue.Assignee), formatJiraUser(issue.Reporter))
	fmt.Fprintf(&b, "Created: %s | Updated: %s\n",
		output.FormatTime(issue.Created), output.FormatTime(issue.Updated))
	if issue.Due != nil && *issue.Due != "" {
		fmt.Fprintf(&b, "Due: %s\n", *issue.Due)
	}

	var meta []string
	if len(issue.Labels) > 0 {
		meta = append(meta, "Labels: "+strings.Join(issue.Labels, ", "))
	}
	if len(issue.Components) > 0 {
		meta = append(meta, "Components: "+strings.Join(issue.Components, ", "))
	}
	if len(issue.FixVersions) > 0 {
		meta = append(meta, "Fix versions: "+strings.Join(issue.FixVersions, ", "))
	}
	if len(issue.AffectsVersions) > 0 {
		meta = append(meta, "Affects versions: "+strings.Join(issue.AffectsVersions, ", "))
	}
	if issue.Parent != nil {
		meta = append(meta, "Parent: "+issue.Parent.Key)
	}
	if len(meta) > 0 {
		b.WriteString(strings.Join(meta, " | "))
		b.WriteByte('\n')
	}
	if strings.TrimSpace(issue.Environment) != "" {
		fmt.Fprintf(&b, "Environment: %s\n", strings.TrimSpace(issue.Environment))
	}
	if len(issue.CustomFields) > 0 {
		keys := make([]string, 0, len(issue.CustomFields))
		for k := range issue.CustomFields {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteString("Custom fields:\n")
		anyCut := false
		for _, k := range keys {
			val := issue.CustomFields[k]
			if compactCustom {
				var cut bool
				val, cut = output.OneLine(val, 120)
				if cut {
					anyCut = true
				}
			}
			fmt.Fprintf(&b, "  %s: %s\n", k, val)
		}
		if anyCut {
			b.WriteString("  (long values shortened; use --fields NAME|ID or --json for full values)\n")
		}
	}
	if len(issue.Subtasks) > 0 {
		b.WriteString("Subtasks:\n")
		for _, st := range issue.Subtasks {
			fmt.Fprintf(&b, "  %s (%s) %s\n", st.Key, st.Status, st.Summary)
		}
	}
	if len(issue.Links) > 0 {
		b.WriteString("Links:\n")
		for _, lk := range issue.Links {
			fmt.Fprintf(&b, "  %s %s (%s) %s\n", lk.Phrase, lk.Issue.Key, lk.Issue.Status, lk.Issue.Summary)
		}
	}
	if len(issue.RemoteLinks) > 0 {
		b.WriteString("External links:\n")
		for _, rl := range issue.RemoteLinks {
			if rl.Relationship != "" {
				fmt.Fprintf(&b, "  %s: %s — %s\n", rl.Relationship, rl.Title, rl.URL)
			} else {
				fmt.Fprintf(&b, "  %s — %s\n", rl.Title, rl.URL)
			}
		}
	}
	if len(issue.Attachments) > 0 {
		fmt.Fprintf(&b, "Attachments (%d):\n", len(issue.Attachments))
		tbl := output.Table{Headers: []string{"ID", "SIZE", "TYPE", "CREATED", "AUTHOR", "NAME"}}
		for _, att := range issue.Attachments {
			author := "—"
			if att.Author != nil && att.Author.Username != "" {
				author = att.Author.Username
			}
			tbl.Rows = append(tbl.Rows, []string{
				att.ID,
				output.FormatBytes(att.Size),
				att.MIMEType,
				output.FormatTime(att.Created),
				author,
				att.Filename,
			})
		}
		b.WriteString(tbl.Render("  "))
	}
	b.WriteString("Description:\n")
	if strings.TrimSpace(issue.Description) == "" {
		b.WriteString("(empty)\n")
	} else {
		desc := strings.ReplaceAll(issue.Description, "\r\n", "\n")
		b.WriteString(desc)
		if !strings.HasSuffix(desc, "\n") {
			b.WriteByte('\n')
		}
	}
	if issue.Comments.Total > 0 || len(issue.Comments.Items) > 0 {
		fmt.Fprintf(&b, "Comments (%d of %d):\n", issue.Comments.Shown, issue.Comments.Total)
		if omitted := issue.Comments.Total - issue.Comments.Shown; omitted > 0 {
			fmt.Fprintf(&b, "%d earlier comments omitted; use --comments all\n", omitted)
		}
		for _, cm := range issue.Comments.Items {
			fmt.Fprintf(&b, "--- %s · %s · %s\n", cm.ID, formatJiraUser(cm.Author), output.FormatTime(cm.Created))
			body := strings.ReplaceAll(cm.Body, "\r\n", "\n")
			b.WriteString(body)
			if !strings.HasSuffix(body, "\n") {
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func formatJiraUser(u *jira.User) string {
	if u == nil {
		return "—"
	}
	return output.FormatUser(u.DisplayName, u.Username)
}

func newJiraSearchCmd(a *app) *cobra.Command {
	var limit, start int
	var fieldsFlag string
	cmd := &cobra.Command{
		Use:     "search JQL",
		Short:   "Search Jira issues using JQL (POST /rest/api/2/search)",
		Long:    "Execute a validated JQL query via POST /rest/api/2/search, paginating up to --limit (default 50, max 1000) from --start. Supports extra columns via --fields, structured output via --json, and saving results with -o FILE.",
		Example: "  atlctl jira search 'project = PROJ AND status != Done'\n  atlctl jira search 'assignee = currentUser()' --limit 20 --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, jc, _, err := a.resolveJira(cmd.Context(), "", "")
			if err != nil {
				return err
			}
			extra := splitCSV(fieldsFlag)
			sr, err := jc.Search(cmd.Context(), jira.SearchOptions{
				JQL:         args[0],
				Start:       start,
				Limit:       limit,
				ExtraFields: extra,
			})
			if err != nil {
				return withHint(err, "use 'atlctl jira field search' to find exact field names or IDs", "unknown_field")
			}
			w := a.writer()
			if a.flags.Output != "" {
				var content string
				if w.JSON {
					b, merr := output.MarshalEnvelopeIndented(res.ProfileName, res.InstanceURL, sr)
					if merr != nil {
						return merr
					}
					content = string(b)
				} else {
					content = formatJiraSearchText(res, sr, extra)
				}
				return w.WriteToFile(a.flags.Output, content, res.ProfileName, res.InstanceURL)
			}
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, sr)
			}
			return w.WriteText(formatJiraSearchText(res, sr, extra))
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum issues to return (1..1000)")
	cmd.Flags().IntVar(&start, "start", 0, "Zero-based start offset")
	cmd.Flags().StringVar(&fieldsFlag, "fields", "", "Comma-separated extra field names or IDs")
	return cmd
}

func formatJiraSearchText(res profile.Resolved, sr *jira.SearchResult, extra []string) string {
	var b strings.Builder
	b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
	b.WriteByte('\n')
	headers := []string{"KEY", "TYPE", "STATUS", "PRIORITY", "ASSIGNEE", "UPDATED", "SUMMARY"}
	extraCols := make([]string, 0, len(extra))
	if len(sr.Issues) > 0 && len(sr.Issues[0].ExtraFields) > 0 {
		for k := range sr.Issues[0].ExtraFields {
			extraCols = append(extraCols, k)
		}
		slices.Sort(extraCols)
		for _, col := range extraCols {
			headers = append(headers, strings.ToUpper(col))
		}
	}
	tbl := output.Table{Headers: headers}
	for _, it := range sr.Issues {
		assignee := "—"
		if it.Assignee != nil && it.Assignee.Username != "" {
			assignee = it.Assignee.Username
		}
		row := []string{
			it.Key,
			it.Type,
			it.Status,
			it.Priority,
			assignee,
			output.FormatTime(it.Updated),
			output.Truncate(it.Summary, 80),
		}
		for _, col := range extraCols {
			row = append(row, it.ExtraFields[col])
		}
		tbl.Rows = append(tbl.Rows, row)
	}
	if len(sr.Issues) > 0 {
		b.WriteString(tbl.Render(""))
	}
	fmt.Fprintf(&b, "shown %d of %d\n", len(sr.Issues), sr.Total)
	return b.String()
}

func newJiraAttachmentListCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "list TARGET",
		Short:   "List attachments on a Jira issue",
		Long:    "List attachment IDs, sizes, MIME types, timestamps, authors, and filenames on a Jira issue without downloading file contents.",
		Example: "  atlctl jira attachment list PROJ-123",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			atts, err := jc.GetAttachments(cmd.Context(), target.Key)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"key":         target.Key,
					"attachments": atts,
				})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(atts) == 0 {
				fmt.Fprintf(&b, "%s: no attachments\n", target.Key)
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"ID", "SIZE", "TYPE", "CREATED", "AUTHOR", "NAME"}}
			for _, att := range atts {
				author := "—"
				if att.Author != nil && att.Author.Username != "" {
					author = att.Author.Username
				}
				tbl.Rows = append(tbl.Rows, []string{
					att.ID,
					output.FormatBytes(att.Size),
					att.MIMEType,
					output.FormatTime(att.Created),
					author,
					att.Filename,
				})
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
}

func newJiraAttachmentDownloadCmd(a *app) *cobra.Command {
	var dirFlag, onlyFlag string
	var force bool
	cmd := &cobra.Command{
		Use:     "download TARGET [ID|NAME...]",
		Short:   "Download Jira issue attachments straight to disk (never prints file contents)",
		Long:    "Stream Jira issue attachments to disk (default <git-root>/docs/jira-attachments/<KEY>, or --dir). Filter by attachment ID/filename arguments or --only MIME/extension prefixes. Skips unchanged files unless --force is set; exits 8 if some downloads fail.",
		Example: "  atlctl jira attachment download PROJ-123\n  atlctl jira attachment download PROJ-123 --only image/,.log\n  atlctl jira attachment download PROJ-123 upload.log --dir ./tmp",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			atts, err := jc.GetAttachments(cmd.Context(), target.Key)
			if err != nil {
				return err
			}
			items := make([]attach.Item, 0, len(atts))
			for _, att := range atts {
				author := ""
				if att.Author != nil {
					author = att.Author.Username
				}
				items = append(items, attach.Item{
					ID:       att.ID,
					Filename: att.Filename,
					MIMEType: att.MIMEType,
					Size:     att.Size,
					URL:      att.ContentURL,
					Created:  att.Created,
					Author:   author,
				})
			}
			filtered, err := attach.Filter(items, args[1:], onlyFlag)
			if err != nil {
				return withHint(err,
					fmt.Sprintf("list attachments with 'atlctl jira attachment list %s' and use an exact ID or file name", target.Key),
					"attachment_not_found")
			}

			cwd := a.cwd()
			base := attach.GitRootOrCWD(cwd)
			targetDir := strings.TrimSpace(dirFlag)
			if targetDir == "" {
				targetDir = attach.DefaultJiraDir(base, target.Key)
			} else {
				base = targetDir
			}

			hc, err := a.newHTTPClient(res.InstanceURL, res.Instance)
			if err != nil {
				return err
			}
			dlRes, dlErr := attach.DownloadAll(cmd.Context(), hc, filtered, attach.DownloadOptions{
				Dir:       targetDir,
				BaseDir:   base,
				Force:     force,
				NameScope: items,
			})
			return a.writeDownloadResult(res, target.Key, len(atts), onlyFlag, cwd, dlRes, dlErr)
		},
	}
	cmd.Flags().StringVar(&dirFlag, "dir", "", "Exact destination directory (default: <git-root>/docs/jira-attachments/<KEY>)")
	cmd.Flags().StringVar(&onlyFlag, "only", "", "Comma-separated MIME prefixes (e.g. image/) or extensions (e.g. .log)")
	cmd.Flags().BoolVar(&force, "force", false, "Re-download existing files even if size matches")
	return cmd
}

func (a *app) writeDownloadResult(res profile.Resolved, label string, totalFound int, onlyFlag, cwd string, dlRes attach.DownloadResult, dlErr error) error {
	if dlErr != nil && output.ExitCodeOf(dlErr) != output.ExitPartial {
		return dlErr
	}
	w := a.writer()
	if w.JSON {
		_ = w.WriteJSON(res.ProfileName, res.InstanceURL, dlRes)
		return dlErr
	}
	var b strings.Builder
	b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
	b.WriteByte('\n')
	if len(dlRes.Files) == 0 {
		if totalFound > 0 && onlyFlag != "" {
			fmt.Fprintf(&b, "%s: %d attachment(s) found, none matched filter %q\n", label, totalFound, onlyFlag)
		} else {
			fmt.Fprintf(&b, "%s: no matching attachments\n", label)
		}
		_ = w.WriteText(b.String())
		return dlErr
	}
	tbl := output.Table{Headers: []string{"ID", "SIZE", "TYPE", "STATUS", "FILE"}}
	counts := map[string]int{}
	for _, f := range dlRes.Files {
		counts[f.Status]++
		status := f.Status
		if f.Status == "failed" && f.Error != "" {
			status = "failed: " + f.Error
		}
		rel := f.Path
		if r, err := filepath.Rel(cwd, f.Path); err == nil && !strings.HasPrefix(r, "..") {
			rel = r
		}
		tbl.Rows = append(tbl.Rows, []string{
			f.ID,
			output.FormatBytes(f.Size),
			f.MIMEType,
			status,
			rel,
		})
	}
	b.WriteString(tbl.Render(""))
	relDir := dlRes.Dir
	if r, err := filepath.Rel(cwd, dlRes.Dir); err == nil && !strings.HasPrefix(r, "..") {
		relDir = r
	}
	fmt.Fprintf(&b, "dir: %s (downloaded=%d skipped=%d rebuilt=%d failed=%d)\n",
		relDir, counts["downloaded"], counts["skipped"], counts["rebuilt"], counts["failed"])
	_ = w.WriteText(b.String())
	return dlErr
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
