package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
)

const maxAllowedValuesText = 20

func formatAllowedValuesCapped(avs []jira.AllowedValue, limit int) string {
	if len(avs) == 0 {
		return "—"
	}
	n := len(avs)
	truncated := false
	if limit > 0 && n > limit {
		n = limit
		truncated = true
	}
	parts := make([]string, 0, n+1)
	for i := 0; i < n; i++ {
		parts = append(parts, avs[i].Display())
	}
	if truncated {
		parts = append(parts, "…")
	}
	return strings.Join(parts, ", ")
}

func newJiraCommentGetCmd(a *app) *cobra.Command {
	var rendered bool
	cmd := &cobra.Command{
		Use:     "get TARGET COMMENT_ID",
		Short:   "Fetch a single Jira comment (optionally with rendered HTML)",
		Long:    "Fetch one comment on a Jira issue by ID. Pass --rendered to also retrieve server-rendered HTML (renderedBody) so you can verify Jira wiki markup formatting.",
		Example: "  atlctl jira comment get PROJ-123 20001\n  atlctl jira comment get PROJ-123 20001 --rendered",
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
			cm, err := jc.GetComment(cmd.Context(), target.Key, commentID, rendered)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, cm)
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			fmt.Fprintf(&b, "Comment %s on %s\n", cm.ID, target.Key)
			fmt.Fprintf(&b, "Author: %s | Created: %s | Updated: %s\n",
				formatJiraUser(cm.Author), output.FormatTime(cm.Created), output.FormatTime(cm.Updated))
			if cm.Visibility != nil {
				fmt.Fprintf(&b, "Visibility: %s:%s\n", cm.Visibility.Type, cm.Visibility.Value)
			}
			b.WriteString("Body:\n")
			body := strings.ReplaceAll(cm.Body, "\r\n", "\n")
			b.WriteString(body)
			if !strings.HasSuffix(body, "\n") {
				b.WriteByte('\n')
			}
			if rendered {
				b.WriteString("Rendered HTML:\n")
				htmlBody := strings.ReplaceAll(cm.RenderedBody, "\r\n", "\n")
				b.WriteString(htmlBody)
				if !strings.HasSuffix(htmlBody, "\n") {
					b.WriteByte('\n')
				}
			}
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().BoolVar(&rendered, "rendered", false, "Include Jira server-rendered HTML (renderedBody)")
	return cmd
}

func newJiraIssueTransitionsCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "transitions TARGET",
		Short:   "List available workflow transitions and their fields for a Jira issue",
		Long:    "Query available Jira workflow transitions for TARGET (expanded with transition screen fields, required flags, types, and allowed values capped at 20 in text mode; full list in --json).",
		Example: "  atlctl jira issue transitions PROJ-123\n  atlctl jira issue transitions PROJ-123 --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, jc, target, err := a.resolveJira(cmd.Context(), args[0], "")
			if err != nil {
				return err
			}
			items, err := jc.GetTransitions(cmd.Context(), target.Key)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{"items": items})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(items) == 0 {
				fmt.Fprintf(&b, "%s: no available transitions\n", target.Key)
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"ID", "NAME", "TO STATUS", "FIELDS"}}
			for _, tr := range items {
				var fLabels []string
				for _, f := range tr.Fields {
					lbl := f.ID
					if f.Required {
						lbl += "*"
					}
					fLabels = append(fLabels, lbl)
				}
				fieldSummary := "—"
				if len(fLabels) > 0 {
					fieldSummary = strings.Join(fLabels, ", ")
				}
				tbl.Rows = append(tbl.Rows, []string{tr.ID, tr.Name, tr.ToStatus, fieldSummary})
			}
			b.WriteString(tbl.Render(""))
			for _, tr := range items {
				if len(tr.Fields) == 0 {
					continue
				}
				fmt.Fprintf(&b, "\nTransition %s (%s -> %s) fields:\n", tr.ID, tr.Name, tr.ToStatus)
				for _, f := range tr.Fields {
					reqStr := "optional"
					if f.Required {
						reqStr = "required"
					}
					line := fmt.Sprintf("  %s (%s): %s, %s", f.ID, f.Name, f.Type, reqStr)
					if len(f.AllowedValues) > 0 {
						line += " | allowed: " + formatAllowedValuesCapped(f.AllowedValues, maxAllowedValuesText)
					}
					b.WriteString(line)
					b.WriteByte('\n')
				}
			}
			return w.WriteText(b.String())
		},
	}
}

func newJiraProjectMetaCmd(a *app) *cobra.Command {
	var typeFlag string
	cmd := &cobra.Command{
		Use:     "meta PROJECT",
		Short:   "Inspect Jira project issue types and field creation metadata",
		Long:    "List available issue types for PROJECT via Jira 9+ DC createmeta, or pass --type TYPE to list fields, required flags, schema types, and allowed values (capped at 20 in text mode; full list in --json).",
		Example: "  atlctl jira project meta PROJ\n  atlctl jira project meta PROJ --type Bug",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectKey := strings.ToUpper(strings.TrimSpace(args[0]))
			if projectKey == "" {
				return output.NewError(output.ExitUsage, "invalid_project_key", "project key must not be empty", "")
			}
			res, jc, _, err := a.resolveJira(cmd.Context(), "", projectKey)
			if err != nil {
				return err
			}
			w := a.writer()
			if strings.TrimSpace(typeFlag) == "" {
				types, err := jc.CreateMetaIssueTypes(cmd.Context(), projectKey)
				if err != nil {
					return err
				}
				if w.JSON {
					return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
						"project":     projectKey,
						"issue_types": types,
					})
				}
				var b strings.Builder
				b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
				b.WriteByte('\n')
				tbl := output.Table{Headers: []string{"ID", "NAME", "SUBTASK", "DESCRIPTION"}}
				for _, it := range types {
					tbl.Rows = append(tbl.Rows, []string{
						it.ID,
						it.Name,
						strconv.FormatBool(it.Subtask),
						output.Truncate(it.Description, 60),
					})
				}
				b.WriteString(tbl.Render(""))
				return w.WriteText(b.String())
			}

			it, err := jc.ResolveIssueType(cmd.Context(), projectKey, typeFlag)
			if err != nil {
				return withHint(err, fmt.Sprintf("run 'atlctl jira project meta %s' to list issue types", projectKey), "unknown_issue_type")
			}
			fields, err := jc.CreateMetaFields(cmd.Context(), projectKey, it.ID)
			if err != nil {
				return err
			}
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"project":    projectKey,
					"issue_type": it,
					"fields":     fields,
				})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			fmt.Fprintf(&b, "Project %s — Issue type: %s (%s)\n", projectKey, it.Name, it.ID)
			tbl := output.Table{Headers: []string{"ID", "NAME", "REQUIRED", "TYPE", "ALLOWED VALUES"}}
			for _, f := range fields {
				reqStr := "no"
				if f.Required {
					reqStr = "yes"
				}
				tbl.Rows = append(tbl.Rows, []string{
					f.ID,
					f.Name,
					reqStr,
					jira.FormatSchemaType(f.Schema),
					formatAllowedValuesCapped(f.AllowedValues, maxAllowedValuesText),
				})
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().StringVar(&typeFlag, "type", "", "Issue type name or ID to inspect create fields")
	return cmd
}

func newJiraProjectComponentsCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "components PROJECT",
		Short:   "List components configured for a Jira project",
		Long:    "List component IDs, names, leads, and descriptions for a Jira project.",
		Example: "  atlctl jira project components PROJ",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectKey := strings.ToUpper(strings.TrimSpace(args[0]))
			if projectKey == "" {
				return output.NewError(output.ExitUsage, "invalid_project_key", "project key must not be empty", "")
			}
			res, jc, _, err := a.resolveJira(cmd.Context(), "", projectKey)
			if err != nil {
				return err
			}
			comps, err := jc.GetComponents(cmd.Context(), projectKey)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"project":    projectKey,
					"components": comps,
				})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(comps) == 0 {
				fmt.Fprintf(&b, "%s: no components\n", projectKey)
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"ID", "NAME", "LEAD", "DESCRIPTION"}}
			for _, c := range comps {
				tbl.Rows = append(tbl.Rows, []string{
					c.ID,
					c.Name,
					formatJiraUser(c.Lead),
					output.Truncate(c.Description, 60),
				})
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
}

func newJiraFieldSearchCmd(a *app) *cobra.Command {
	var customOnly bool
	cmd := &cobra.Command{
		Use:     "search QUERY",
		Short:   "Search Jira fields by name or ID substring (exact matches first)",
		Long:    "Search all Jira fields (/rest/api/2/field) by case-insensitive substring match against name or ID, placing exact matches first. Use --custom to show only custom fields.",
		Example: "  atlctl jira field search epic\n  atlctl jira field search env --custom",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, jc, _, err := a.resolveJira(cmd.Context(), "", "")
			if err != nil {
				return err
			}
			fields, err := jc.SearchFields(cmd.Context(), args[0], customOnly)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"query":  args[0],
					"fields": fields,
				})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(fields) == 0 {
				fmt.Fprintf(&b, "no fields matching %q\n", args[0])
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"ID", "NAME", "TYPE", "CUSTOM"}}
			for _, f := range fields {
				tbl.Rows = append(tbl.Rows, []string{
					f.ID,
					f.Name,
					jira.FormatSchemaType(f.Schema),
					strconv.FormatBool(f.Custom),
				})
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().BoolVar(&customOnly, "custom", false, "Return only custom fields")
	return cmd
}

func newJiraFieldOptionsCmd(a *app) *cobra.Command {
	var projectFlag, typeFlag, issueFlag string
	cmd := &cobra.Command{
		Use:     "options FIELD",
		Short:   "List allowed values for a Jira field from createmeta or editmeta",
		Long:    "Inspect allowed values for FIELD (exact field ID or name). Pass either --project P --type TYPE (createmeta) or --issue TARGET (editmeta).",
		Example: "  atlctl jira field options Priority --project PROJ --type Bug\n  atlctl jira field options customfield_10200 --issue PROJ-123",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			hasIssue := strings.TrimSpace(issueFlag) != ""
			hasProj := strings.TrimSpace(projectFlag) != ""
			hasType := strings.TrimSpace(typeFlag) != ""
			if hasIssue && (hasProj || hasType) {
				return output.NewError(output.ExitUsage, "conflicting_flags",
					"--issue cannot be combined with --project or --type",
					"use either --issue TARGET or both --project P and --type TYPE")
			}
			if !hasIssue && (!hasProj || !hasType) {
				return output.NewError(output.ExitUsage, "missing_scope",
					"specify either --issue TARGET or both --project P and --type TYPE", "")
			}

			var rawTarget, projKey, issueKey string
			if hasIssue {
				rawTarget = issueFlag
			} else {
				projKey = strings.ToUpper(strings.TrimSpace(projectFlag))
			}
			res, jc, target, err := a.resolveJira(cmd.Context(), rawTarget, projKey)
			if err != nil {
				return err
			}
			if hasIssue {
				issueKey = target.Key
			}
			fm, err := jc.GetFieldOptions(cmd.Context(), args[0], projKey, typeFlag, issueKey)
			if err != nil {
				err = withHint(err, "use 'atlctl jira field search' or 'atlctl jira project meta' to find exact field names or IDs", "unknown_field")
				if projKey != "" {
					err = withHint(err, fmt.Sprintf("run 'atlctl jira project meta %s' to list issue types", projKey), "unknown_issue_type")
				}
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, fm)
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			reqStr := "no"
			if fm.Required {
				reqStr = "yes"
			}
			fmt.Fprintf(&b, "Field: %s (%s) | Type: %s | Required: %s\n",
				fm.Name, fm.ID, jira.FormatSchemaType(fm.Schema), reqStr)
			if len(fm.AllowedValues) == 0 {
				b.WriteString("No allowed values listed\n")
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"ID", "VALUE"}}
			for _, av := range fm.AllowedValues {
				tbl.Rows = append(tbl.Rows, []string{av.ID, av.Display()})
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "Project key (requires --type)")
	cmd.Flags().StringVar(&typeFlag, "type", "", "Issue type name or ID (requires --project)")
	cmd.Flags().StringVar(&issueFlag, "issue", "", "Existing issue key or URL (uses editmeta)")
	return cmd
}

func newJiraLinkTypesCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "types",
		Short:   "List configured Jira issue link types",
		Long:    "List all issue link types configured on the Jira Data Center instance with their outward and inward phrases.",
		Example: "  atlctl jira link types",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, jc, _, err := a.resolveJira(cmd.Context(), "", "")
			if err != nil {
				return err
			}
			types, err := jc.GetLinkTypes(cmd.Context())
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{"link_types": types})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			tbl := output.Table{Headers: []string{"ID", "NAME", "OUTWARD", "INWARD"}}
			for _, lt := range types {
				tbl.Rows = append(tbl.Rows, []string{lt.ID, lt.Name, lt.Outward, lt.Inward})
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
}

func newJiraUserSearchCmd(a *app) *cobra.Command {
	var projectFlag, issueFlag string
	cmd := &cobra.Command{
		Use:     "search QUERY",
		Short:   "Search Jira Data Center users (optionally assignable to a project or issue)",
		Long:    "Search Jira Data Center users using the username= query parameter. Pass --project P or --issue TARGET to restrict results to assignable users.",
		Example: "  atlctl jira user search petrov\n  atlctl jira user search petrov --project PROJ\n  atlctl jira user search petrov --issue PROJ-123",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			hasProj := strings.TrimSpace(projectFlag) != ""
			hasIssue := strings.TrimSpace(issueFlag) != ""
			if hasProj && hasIssue {
				return output.NewError(output.ExitUsage, "conflicting_flags",
					"--project and --issue are mutually exclusive", "")
			}
			var rawTarget, projKey, issueKey string
			if hasIssue {
				rawTarget = issueFlag
			} else if hasProj {
				projKey = strings.ToUpper(strings.TrimSpace(projectFlag))
			}
			res, jc, target, err := a.resolveJira(cmd.Context(), rawTarget, projKey)
			if err != nil {
				return err
			}
			if hasIssue {
				issueKey = target.Key
			}
			users, err := jc.SearchUsers(cmd.Context(), args[0], projKey, issueKey)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"query": args[0],
					"users": users,
				})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(users) == 0 {
				fmt.Fprintf(&b, "no users matching %q\n", args[0])
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"USERNAME", "DISPLAY NAME", "ACTIVE"}}
			for _, u := range users {
				tbl.Rows = append(tbl.Rows, []string{u.Username, u.DisplayName, strconv.FormatBool(u.Active)})
			}
			b.WriteString(tbl.Render(""))
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().StringVar(&projectFlag, "project", "", "Restrict search to users assignable in PROJECT")
	cmd.Flags().StringVar(&issueFlag, "issue", "", "Restrict search to users assignable to TARGET issue")
	return cmd
}
