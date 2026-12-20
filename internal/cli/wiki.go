package cli

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/attach"
	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/confluence"
	"github.com/zinin/atlctl/internal/convert"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
)

func newWikiCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wiki",
		Short: "Read and manage Confluence Data Center content and convert Markdown/storage offline",
		Long:  "Interact with Confluence Data Center REST API: list and inspect spaces, read and edit pages as Markdown or XHTML storage, list child pages and comments, run CQL searches, list or transfer attachments, and convert between Markdown and storage XHTML offline with 'wiki convert'. Target pages by numeric ID, SPACE:Title, or full Confluence URL (including /x/ short links), and spaces by key (~user for personal) or space URL.",
	}
	pageCmd := &cobra.Command{
		Use:   "page",
		Short: "Work with Confluence pages",
		Long:  "Read, inspect versions/children, create, update, move, restore, and delete Confluence Data Center pages.",
	}
	pageCmd.AddCommand(
		newWikiPageGetCmd(a),
		newWikiPageChildrenCmd(a),
		newWikiPageVersionsCmd(a),
		newWikiPageCreateCmd(a),
		newWikiPageUpdateCmd(a),
		newWikiPageMoveCmd(a),
		newWikiPageDeleteCmd(a),
		newWikiPageRestoreCmd(a),
	)

	commentCmd := &cobra.Command{
		Use:   "comment",
		Short: "Work with Confluence page comments",
		Long:  "Read, add, and delete comments on Confluence Data Center pages.",
	}
	commentCmd.AddCommand(
		newWikiCommentListCmd(a),
		newWikiCommentAddCmd(a),
		newWikiCommentDeleteCmd(a),
	)

	labelCmd := &cobra.Command{
		Use:   "label",
		Short: "Add or remove labels on Confluence pages",
		Long:  "Manage global labels on Confluence Data Center pages.",
	}
	labelCmd.AddCommand(
		newWikiLabelAddCmd(a),
		newWikiLabelRemoveCmd(a),
	)

	attachCmd := &cobra.Command{
		Use:   "attachment",
		Short: "List, download, upload, and delete Confluence page attachments",
		Long:  "Inspect attachment metadata, stream Confluence page attachments to disk, or upload/replace and delete attachments.",
	}
	attachCmd.AddCommand(
		newWikiAttachmentListCmd(a),
		newWikiAttachmentDownloadCmd(a),
		newWikiAttachmentUploadCmd(a),
		newWikiAttachmentDeleteCmd(a),
	)

	cmd.AddCommand(
		newWikiSpaceCmd(a),
		pageCmd,
		newWikiSearchCmd(a),
		commentCmd,
		labelCmd,
		attachCmd,
		newWikiConvertCmd(a),
	)
	return cmd
}

func (a *app) resolveWiki(ctx context.Context, rawTarget string) (profile.Resolved, *config.Config, *confluence.Client, profile.ConfluenceTarget, error) {
	var target profile.ConfluenceTarget
	var err error
	if rawTarget != "" {
		target, err = profile.ParseConfluenceTarget(rawTarget)
		if err != nil {
			return profile.Resolved{}, nil, nil, target, err
		}
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return profile.Resolved{}, nil, nil, target, err
	}
	res, err := a.newResolver(cfg).Resolve(ctx, profile.ResolveRequest{
		Product:         profile.ProductConfluence,
		ExplicitProfile: a.effectiveProfile(),
		TargetURL:       target.RawURL,
		CWD:             a.cwd(),
	})
	if err != nil {
		return profile.Resolved{}, nil, nil, target, err
	}
	a.logDebugResolved(res)
	if err := profile.RequireToken(res); err != nil {
		return profile.Resolved{}, nil, nil, target, err
	}
	hc, err := a.newHTTPClient(res.InstanceURL, res.Instance)
	if err != nil {
		return profile.Resolved{}, nil, nil, target, err
	}
	return res, cfg, confluence.New(hc), target, nil
}

func (a *app) fetchWikiPage(ctx context.Context, cc *confluence.Client, target profile.ConfluenceTarget, ver int) (*confluence.Page, error) {
	if target.ShortCode != "" {
		loc, err := cc.ResolveShortLink(ctx, target.ShortCode)
		if err != nil {
			return nil, err
		}
		if baseU, perr := url.Parse(cc.BaseURL() + "/x/" + url.PathEscape(target.ShortCode)); perr == nil {
			if refU, rerr := url.Parse(loc); rerr == nil {
				loc = baseU.ResolveReference(refU).String()
			}
		}
		resolvedTarget, err := profile.ParseConfluenceTarget(loc)
		if err != nil {
			return nil, err
		}
		target = resolvedTarget
	}
	if target.PageID != "" {
		p, _, err := cc.GetPageByID(ctx, target.PageID, ver)
		return p, err
	}
	p, _, err := cc.GetPageByTitle(ctx, target.SpaceKey, target.Title)
	if err != nil {
		return nil, withHint(err,
			fmt.Sprintf("try searching with: atlctl wiki search --title %q --space %s", target.Title, target.SpaceKey),
			"page_not_found")
	}
	if ver > 0 {
		p, _, err = cc.GetPageByID(ctx, p.ID, ver)
		return p, err
	}
	return p, nil
}

func (a *app) resolveWikiPageID(ctx context.Context, cc *confluence.Client, target profile.ConfluenceTarget) (string, string, error) {
	if target.PageID != "" {
		return target.PageID, "", nil
	}
	p, err := a.fetchWikiPage(ctx, cc, target, 0)
	if err != nil {
		return "", "", err
	}
	return p.ID, p.Title, nil
}

func wikiConvertOpts(ctx context.Context, cfg *config.Config, res profile.Resolved, cc *confluence.Client, spaceKey, pageID string) convert.StorageToMarkdownOptions {
	jiraBase := ""
	if cfg != nil && res.ProfileName != "" {
		jiraBase = cfg.Profiles[res.ProfileName].Jira
	}
	return convert.StorageToMarkdownOptions{
		BaseURL:     res.InstanceURL,
		JiraBaseURL: jiraBase,
		SpaceKey:    spaceKey,
		PageID:      pageID,
		ResolveUser: func(userKey, username string) (string, string, bool) {
			if userKey != "" {
				if u, err := cc.GetUserByKey(ctx, userKey); err == nil && u != nil {
					uname := u.Username
					if uname == "" {
						uname = username
					}
					if uname != "" {
						return u.DisplayName, uname, true
					}
				}
			}
			if username != "" {
				if u, err := cc.GetUserByUsername(ctx, username); err == nil && u != nil {
					uname := u.Username
					if uname == "" {
						uname = username
					}
					return u.DisplayName, uname, true
				}
				return username, username, true
			}
			return "", "", false
		},
	}
}

func newWikiPageGetCmd(a *app) *cobra.Command {
	var formatFlag string
	var versionFlag int

	cmd := &cobra.Command{
		Use:     "get TARGET",
		Short:   "Fetch a Confluence page in clean Markdown or raw XHTML storage format",
		Long:    "Fetch a Confluence page by numeric ID, SPACE:Title, or URL (including /x/ short links) and render its body as clean Markdown (--format md) or raw XHTML storage (--format storage). Use --version N for historical versions and -o FILE to write the body to a file while keeping metadata on stdout.",
		Example: "  atlctl wiki page get 123456\n  atlctl wiki page get 'DEV:Architecture'\n  atlctl wiki page get 123456 --format storage -o page.xml\n  atlctl wiki page get 123456 --version 5",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			format := strings.ToLower(strings.TrimSpace(formatFlag))
			if format != "md" && format != "storage" {
				return output.NewError(output.ExitUsage, "invalid_format",
					fmt.Sprintf("invalid --format %q (use md or storage)", formatFlag), "")
			}
			res, cfg, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			page, err := a.fetchWikiPage(cmd.Context(), cc, target, versionFlag)
			if err != nil {
				return err
			}

			convOpts := wikiConvertOpts(cmd.Context(), cfg, res, cc, page.Space.Key, page.ID)
			bodyStr := page.StorageBody
			if format == "md" {
				bodyStr, err = convert.StorageToMarkdown(page.StorageBody, convOpts)
				if err != nil {
					return withStorageInspectHint(err)
				}
			}
			editability, edErr := convert.CheckMarkdownEditable(page.StorageBody, convOpts, convert.MarkdownToStorageOptions{
				BaseURL: res.InstanceURL,
				PageID:  page.ID,
			})
			if edErr != nil {
				editability = convert.Editability{Editable: false, Reasons: []string{"storage XHTML parse error"}}
			}

			w := a.writer()
			bodyObj := map[string]any{"format": format, "value": bodyStr}
			var savedBytes, savedLines int
			if a.flags.Output != "" {
				savedBytes, err = output.WriteAtomicFile(a.flags.Output, bodyStr, 0o600)
				if err != nil {
					return err
				}
				savedLines = countLines(bodyStr)
				bodyObj = map[string]any{
					"format": format,
					"file":   a.flags.Output,
					"bytes":  savedBytes,
				}
			}

			if w.JSON {
				var labelsVal any = page.Labels
				var childrenVal any = page.ChildrenCount
				var childrenPartialVal any = page.ChildrenCountPartial
				var attachmentsVal any = page.AttachmentsCount
				var attachmentsPartialVal any = page.AttachmentsCountPartial
				if versionFlag > 0 {
					labelsVal = nil
					childrenVal = nil
					childrenPartialVal = nil
					attachmentsVal = nil
					attachmentsPartialVal = nil
				}
				data := map[string]any{
					"id":                        page.ID,
					"title":                     page.Title,
					"status":                    page.Status,
					"url":                       page.URL,
					"space":                     page.Space,
					"version":                   page.Version,
					"created":                   page.Created,
					"ancestors":                 page.Ancestors,
					"parent":                    page.Parent,
					"labels":                    labelsVal,
					"children_count":            childrenVal,
					"children_count_partial":    childrenPartialVal,
					"attachments_count":         attachmentsVal,
					"attachments_count_partial": attachmentsPartialVal,
					"markdown_editable":         editability.Editable,
					"body":                      bodyObj,
				}
				if len(editability.Reasons) > 0 {
					data["markdown_editable_reasons"] = editability.Reasons
				}
				if editability.FirstDiff != nil {
					data["markdown_editable_diff"] = editability.FirstDiff
				}
				return w.WriteJSON(res.ProfileName, res.InstanceURL, data)
			}

			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			fmt.Fprintf(&b, "Page %s: %s\n", page.ID, page.Title)
			spacePart := page.Space.Key
			if page.Space.Name != "" {
				spacePart = fmt.Sprintf("%s (%s)", page.Space.Key, page.Space.Name)
			}
			fmt.Fprintf(&b, "Space: %s | Version: %d (%s by %s)\n",
				spacePart, page.Version.Number, output.FormatTime(page.Version.When), formatWikiUser(page.Version.By))
			fmt.Fprintf(&b, "Created: %s by %s\n",
				output.FormatTime(page.Created.When), formatWikiUser(page.Created.By))
			if len(page.Ancestors) > 0 {
				titles := make([]string, 0, len(page.Ancestors))
				for _, anc := range page.Ancestors {
					titles = append(titles, anc.Title)
				}
				parentID := page.Ancestors[len(page.Ancestors)-1].ID
				fmt.Fprintf(&b, "Parent: %s %s\n", parentID, strings.Join(titles, " › "))
			}
			if versionFlag == 0 {
				labelStr := "—"
				if len(page.Labels) > 0 {
					labelStr = strings.Join(page.Labels, ", ")
				}
				childrenStr := fmt.Sprintf("%d", page.ChildrenCount)
				if page.ChildrenCountPartial {
					childrenStr += "+"
				}
				attachmentsStr := fmt.Sprintf("%d", page.AttachmentsCount)
				if page.AttachmentsCountPartial {
					attachmentsStr += "+"
				}
				fmt.Fprintf(&b, "Labels: %s | Children: %s | Attachments: %s\n",
					labelStr, childrenStr, attachmentsStr)
			}
			fmt.Fprintf(&b, "URL: %s\n", page.URL)
			if editability.Editable {
				b.WriteString("Markdown editable: yes\n")
			} else {
				fmt.Fprintf(&b, "Markdown editable: no (%s)\n", formatEditabilitySummary(editability))
			}

			if a.flags.Output != "" {
				fmt.Fprintf(&b, "body: %s (%d bytes, %d lines, %s)\n", a.flags.Output, savedBytes, savedLines, format)
				return w.WriteText(b.String())
			}

			b.WriteString("---\n")
			if strings.TrimSpace(bodyStr) == "" {
				b.WriteString("(empty page)\n")
			} else {
				b.WriteString(bodyStr)
				if !strings.HasSuffix(bodyStr, "\n") {
					b.WriteByte('\n')
				}
			}
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().StringVar(&formatFlag, "format", "md", "Output body format: md or storage")
	cmd.Flags().IntVar(&versionFlag, "version", 0, "Fetch historical page version N")
	return cmd
}

func formatEditabilitySummary(ed convert.Editability) string {
	summary := strings.Join(ed.Reasons, ", ")
	if ed.FirstDiff != nil {
		diffPart := fmt.Sprintf("first diff at %s: before %s | after %s",
			ed.FirstDiff.Location, ed.FirstDiff.Before, ed.FirstDiff.After)
		if summary == "" {
			return diffPart
		}
		return summary + "; " + diffPart
	}
	return summary
}

func formatWikiUser(u *confluence.User) string {
	if u == nil {
		return "—"
	}
	return output.FormatUser(u.DisplayName, u.Username)
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func newWikiSearchCmd(a *app) *cobra.Command {
	var textFlag, titleFlag, spaceFlag, typeFlag string
	var limit, start int

	cmd := &cobra.Command{
		Use:     "search [CQL]",
		Short:   "Search Confluence content via CQL, --text, or --title",
		Long:    "Search Confluence Data Center via GET /rest/api/search using a raw CQL query, --text, or --title, optionally filtered by --space and --type (page|blogpost|comment|attachment). Supports --limit (default 25, max 200), --start, --json, and -o FILE.",
		Example: "  atlctl wiki search --text 'backup' --space '~user'\n  atlctl wiki search --title 'Runbook'\n  atlctl wiki search 'space = DEV AND label = ops'",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cql := ""
			if len(args) == 1 {
				cql = args[0]
			}
			if typeFlag != "" {
				switch typeFlag {
				case "page", "blogpost", "comment", "attachment":
				default:
					return output.NewError(output.ExitUsage, "invalid_type",
						fmt.Sprintf("invalid --type %q (use page, blogpost, comment, or attachment)", typeFlag), "")
				}
			}
			if strings.TrimSpace(cql) == "" && strings.TrimSpace(textFlag) == "" && strings.TrimSpace(titleFlag) == "" {
				return output.NewError(output.ExitUsage, "missing_search_query",
					"wiki search requires a CQL query, --text, or --title", "")
			}
			res, _, cc, _, err := a.resolveWiki(cmd.Context(), "")
			if err != nil {
				return err
			}
			sr, err := cc.Search(cmd.Context(), confluence.SearchOptions{
				CQL:   cql,
				Text:  textFlag,
				Title: titleFlag,
				Space: spaceFlag,
				Type:  typeFlag,
				Start: start,
				Limit: limit,
			})
			if err != nil {
				return err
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
					content = formatWikiSearchText(res, sr)
				}
				return w.WriteToFile(a.flags.Output, content, res.ProfileName, res.InstanceURL)
			}
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, sr)
			}
			return w.WriteText(formatWikiSearchText(res, sr))
		},
	}
	cmd.Flags().StringVar(&textFlag, "text", "", "Full-text search phrase (builds siteSearch ~ ...)")
	cmd.Flags().StringVar(&titleFlag, "title", "", "Title search phrase (builds title ~ ...)")
	cmd.Flags().StringVar(&spaceFlag, "space", "", "Filter by space key")
	cmd.Flags().StringVar(&typeFlag, "type", "", "Filter by content type: page|blogpost|comment|attachment")
	cmd.Flags().IntVar(&limit, "limit", 25, "Maximum results (1..200)")
	cmd.Flags().IntVar(&start, "start", 0, "Zero-based start offset")
	return cmd
}

func formatWikiSearchText(res profile.Resolved, sr *confluence.SearchResult) string {
	var b strings.Builder
	b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
	b.WriteByte('\n')
	if len(sr.Results) == 0 {
		b.WriteString("No results.\n")
		return b.String()
	}
	tbl := output.Table{Headers: []string{"ID", "TYPE", "SPACE", "UPDATED", "TITLE"}}
	for _, it := range sr.Results {
		tbl.Rows = append(tbl.Rows, []string{
			it.ID,
			it.Type,
			it.Space,
			output.FormatTime(it.LastModified),
			output.Truncate(it.Title, 80),
		})
	}
	b.WriteString(tbl.Render(""))
	for _, it := range sr.Results {
		if it.Excerpt != "" {
			fmt.Fprintf(&b, "  [%s] %s\n", it.ID, strings.ReplaceAll(it.Excerpt, "\n", " "))
		}
	}
	fmt.Fprintf(&b, "shown %d of %d\n", len(sr.Results), sr.Total)
	return b.String()
}

func newWikiPageChildrenCmd(a *app) *cobra.Command {
	var limit int
	var all bool
	cmd := &cobra.Command{
		Use:     "children TARGET",
		Short:   "List direct child pages of a Confluence page",
		Long:    "List direct child pages of TARGET. Note: results are returned in Confluence API order, which may differ from the manual sidebar order shown in the browser.",
		Example: "  atlctl wiki page children 123456\n  atlctl wiki page children 123456 --all",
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
			items, more, err := cc.GetChildren(cmd.Context(), pageID, limit, all)
			if err != nil {
				return err
			}
			if more && a.rt != nil && a.rt.Err != nil {
				_, _ = fmt.Fprintf(a.rt.Err, "note: showing first %d child pages; more exist\n", len(items))
			}
			w := a.writer()
			if w.JSON {
				data := map[string]any{
					"page_id": pageID,
					"items":   items,
				}
				if more {
					data["truncated"] = true
				}
				return w.WriteJSON(res.ProfileName, res.InstanceURL, data)
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(items) == 0 {
				fmt.Fprintf(&b, "Page %s: no child pages\n", pageID)
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"ID", "UPDATED", "TITLE"}}
			for _, it := range items {
				tbl.Rows = append(tbl.Rows, []string{it.ID, output.FormatTime(it.Updated), it.Title})
			}
			b.WriteString(tbl.Render(""))
			fmt.Fprintf(&b, "total shown: %d\n", len(items))
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum child pages to fetch")
	cmd.Flags().BoolVar(&all, "all", false, "Fetch all child pages (up to 2000)")
	return cmd
}

func newWikiCommentListCmd(a *app) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:     "list TARGET",
		Short:   "List footer and inline comments on a Confluence page",
		Long:    "Fetch footer and inline comments (including threaded replies via depth=all) on TARGET and convert comment bodies from storage XHTML to Markdown. Falls back to raw storage XHTML with a stderr warning if a comment cannot be converted.",
		Example: "  atlctl wiki comment list 123456\n  atlctl wiki comment list 123456 --limit 50 --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, cfg, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			pageID, _, err := a.resolveWikiPageID(cmd.Context(), cc, target)
			if err != nil {
				return err
			}
			comments, spaceKey, err := cc.GetComments(cmd.Context(), pageID, limit)
			if err != nil {
				return err
			}
			if spaceKey == "" {
				spaceKey = target.SpaceKey
			}
			convOpts := wikiConvertOpts(cmd.Context(), cfg, res, cc, spaceKey, pageID)
			for i := range comments {
				md, cerr := convert.StorageToMarkdown(comments[i].StorageBody, convOpts)
				if cerr == nil {
					comments[i].Body = md
				} else {
					comments[i].Body = comments[i].StorageBody
					if a.rt != nil && a.rt.Err != nil {
						_, _ = fmt.Fprintf(a.rt.Err, "warning: comment %s: cannot convert to Markdown (%v); showing storage XHTML\n", comments[i].ID, cerr)
					}
				}
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"page_id":  pageID,
					"comments": comments,
				})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(comments) == 0 {
				fmt.Fprintf(&b, "Page %s: no comments\n", pageID)
				return w.WriteText(b.String())
			}
			for _, cm := range comments {
				replyPart := ""
				if cm.ParentID != "" {
					replyPart = " · reply-to " + cm.ParentID
				}
				fmt.Fprintf(&b, "--- %s · %s · %s · %s%s\n",
					cm.ID, formatWikiUser(cm.Author), output.FormatTime(cm.Created), cm.Location, replyPart)
				b.WriteString(cm.Body)
				if !strings.HasSuffix(cm.Body, "\n") {
					b.WriteByte('\n')
				}
			}
			return w.WriteText(b.String())
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 100, "Maximum comments to fetch")
	return cmd
}

func newWikiAttachmentListCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "list TARGET",
		Short:   "List attachments on a Confluence page",
		Long:    "List attachment IDs, sizes, MIME types, versions, timestamps, authors, and filenames on a Confluence page without downloading file contents.",
		Example: "  atlctl wiki attachment list 123456",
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
			atts, err := cc.GetAttachments(cmd.Context(), pageID)
			if err != nil {
				return err
			}
			w := a.writer()
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, map[string]any{
					"page_id":     pageID,
					"attachments": atts,
				})
			}
			var b strings.Builder
			b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
			b.WriteByte('\n')
			if len(atts) == 0 {
				fmt.Fprintf(&b, "Page %s: no attachments\n", pageID)
				return w.WriteText(b.String())
			}
			tbl := output.Table{Headers: []string{"ID", "SIZE", "TYPE", "VERSION", "UPDATED", "AUTHOR", "NAME"}}
			for _, att := range atts {
				author := "—"
				if att.Author != nil && att.Author.Username != "" {
					author = att.Author.Username
				}
				tbl.Rows = append(tbl.Rows, []string{
					att.ID,
					output.FormatBytes(att.Size),
					att.MIMEType,
					fmt.Sprintf("v%d", att.Version),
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

func newWikiAttachmentDownloadCmd(a *app) *cobra.Command {
	var dirFlag, onlyFlag string
	var force bool
	cmd := &cobra.Command{
		Use:     "download TARGET [ID|NAME...]",
		Short:   "Download Confluence page attachments straight to disk (never prints file contents)",
		Long:    "Stream Confluence page attachments to disk (default <git-root>/docs/wiki-attachments/<pageId>-<slug>, or --dir). Filter by attachment ID/filename arguments, a /download/attachments/ URL, or --only MIME/extension prefixes. Skips unchanged files unless --force is set; exits 8 if some downloads fail.",
		Example: "  atlctl wiki attachment download 123456\n  atlctl wiki attachment download 123456 --only image/\n  atlctl wiki attachment download https://wiki.example.com/download/attachments/123456/diagram.png",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, _, cc, target, err := a.resolveWiki(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			pageID, pageTitle, err := a.resolveWikiPageID(cmd.Context(), cc, target)
			if err != nil {
				return err
			}
			if pageTitle == "" && strings.TrimSpace(dirFlag) == "" {
				if p, _, perr := cc.GetPageByID(cmd.Context(), pageID, 0); perr == nil && p != nil {
					pageTitle = p.Title
				}
			}
			atts, err := cc.GetAttachments(cmd.Context(), pageID)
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
					URL:      att.DownloadURL,
					Created:  att.Created,
					Author:   author,
					Version:  att.Version,
					PageID:   pageID,
					IsWiki:   true,
				})
			}
			selectors := args[1:]
			if len(selectors) == 0 && target.AttachmentName != "" {
				selectors = []string{target.AttachmentName}
			}
			filtered, err := attach.Filter(items, selectors, onlyFlag)
			if err != nil {
				return withHint(err,
					fmt.Sprintf("list attachments with 'atlctl wiki attachment list %s' and use an exact ID or file name", pageID),
					"attachment_not_found")
			}

			cwd := a.cwd()
			base := attach.GitRootOrCWD(cwd)
			targetDir := strings.TrimSpace(dirFlag)
			if targetDir == "" {
				targetDir = attach.DefaultWikiDir(base, pageID, pageTitle)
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
			return a.writeDownloadResult(res, "Page "+pageID, len(atts), onlyFlag, cwd, dlRes, dlErr)
		},
	}
	cmd.Flags().StringVar(&dirFlag, "dir", "", "Exact destination directory (default: <git-root>/docs/wiki-attachments/<pageId>-<slug>)")
	cmd.Flags().StringVar(&onlyFlag, "only", "", "Comma-separated MIME prefixes (e.g. image/) or extensions (e.g. .pdf)")
	cmd.Flags().BoolVar(&force, "force", false, "Re-download existing files even if size matches")
	return cmd
}
