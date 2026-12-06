package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/confluence"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
)

func newWikiSpaceCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "space",
		Short: "Work with Confluence spaces",
		Long:  "List and inspect Confluence Data Center global and personal spaces.",
	}
	cmd.AddCommand(
		newWikiSpaceListCmd(a),
		newWikiSpaceGetCmd(a),
	)
	return cmd
}

func (a *app) resolveWikiSpace(ctx context.Context, rawTarget string) (profile.Resolved, *config.Config, *confluence.Client, profile.ConfluenceSpaceTarget, error) {
	target, err := profile.ParseConfluenceSpaceTarget(rawTarget)
	if err != nil {
		return profile.Resolved{}, nil, nil, target, err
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
	return res, cfg, a.confluenceClient(hc), target, nil
}

func formatSpaceHomepage(hp *confluence.SpaceHomepage) string {
	if hp == nil {
		return "—"
	}
	id := strings.TrimSpace(hp.ID)
	if id == "" {
		return "—"
	}
	title := strings.TrimSpace(hp.Title)
	if title != "" {
		return fmt.Sprintf("%s (%s)", id, title)
	}
	return id
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func newWikiSpaceListCmd(a *app) *cobra.Command {
	var typeFlag, statusFlag string
	var limit int
	var all bool

	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List Confluence spaces",
		Long:    "List global and personal Confluence Data Center spaces via GET /rest/api/space. Filter by --type (global|personal) and --status (current|archived). Supports --limit (default 50), --all (up to 2000), --json, and -o FILE.",
		Example: "  atlctl wiki space list\n  atlctl wiki space list --type personal\n  atlctl wiki space list --status archived --json\n  atlctl wiki space list --all -o spaces.txt",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			spaceType := strings.ToLower(strings.TrimSpace(typeFlag))
			if spaceType != "" && spaceType != "global" && spaceType != "personal" {
				return output.NewError(output.ExitUsage, "invalid_type",
					fmt.Sprintf("invalid --type %q (use global or personal)", typeFlag), "")
			}
			spaceStatus := strings.ToLower(strings.TrimSpace(statusFlag))
			if spaceStatus != "" && spaceStatus != "current" && spaceStatus != "archived" {
				return output.NewError(output.ExitUsage, "invalid_status",
					fmt.Sprintf("invalid --status %q (use current or archived)", statusFlag), "")
			}
			if cmd.Flags().Changed("limit") && limit <= 0 {
				return output.NewError(output.ExitUsage, "invalid_limit",
					fmt.Sprintf("invalid --limit %d (must be a positive integer)", limit), "")
			}

			res, _, cc, _, err := a.resolveWiki(cmd.Context(), "")
			if err != nil {
				return err
			}
			items, more, err := cc.ListSpaces(cmd.Context(), confluence.ListSpacesOptions{
				Type:   spaceType,
				Status: spaceStatus,
				Limit:  limit,
				All:    all,
			})
			if err != nil {
				return err
			}
			if items == nil {
				items = []confluence.SpaceSummary{}
			}
			if more && a.rt != nil && a.rt.Err != nil {
				_, _ = fmt.Fprintf(a.rt.Err, "note: showing first %d spaces; more exist\n", len(items))
			}

			data := map[string]any{
				"spaces": items,
			}
			if more {
				data["truncated"] = true
			}

			w := a.writer()
			if a.flags.Output != "" {
				var content string
				if w.JSON {
					b, merr := output.MarshalEnvelopeIndented(res.ProfileName, res.InstanceURL, data)
					if merr != nil {
						return merr
					}
					content = string(b)
				} else {
					content = formatWikiSpaceListText(res, items)
				}
				return w.WriteToFile(a.flags.Output, content, res.ProfileName, res.InstanceURL)
			}
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, data)
			}
			return w.WriteText(formatWikiSpaceListText(res, items))
		},
	}

	cmd.Flags().StringVar(&typeFlag, "type", "", "Filter by space type: global|personal")
	cmd.Flags().StringVar(&statusFlag, "status", "", "Filter by space status: current|archived")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum spaces to fetch")
	cmd.Flags().BoolVar(&all, "all", false, "Fetch all spaces (up to 2000)")
	return cmd
}

func formatWikiSpaceListText(res profile.Resolved, items []confluence.SpaceSummary) string {
	var b strings.Builder
	b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
	b.WriteByte('\n')
	if len(items) == 0 {
		b.WriteString("No spaces found.\n")
		return b.String()
	}
	tbl := output.Table{Headers: []string{"KEY", "TYPE", "STATUS", "NAME", "HOMEPAGE"}}
	for _, sp := range items {
		hp := "—"
		if sp.Homepage != nil && strings.TrimSpace(sp.Homepage.ID) != "" {
			hp = strings.TrimSpace(sp.Homepage.ID)
		}
		tbl.Rows = append(tbl.Rows, []string{
			sp.Key,
			dashIfEmpty(sp.Type),
			dashIfEmpty(sp.Status),
			output.Truncate(sp.Name, 80),
			hp,
		})
	}
	b.WriteString(tbl.Render(""))
	fmt.Fprintf(&b, "total shown: %d\n", len(items))
	return b.String()
}

func newWikiSpaceGetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "get TARGET",
		Short:   "Fetch a Confluence space card by key or URL",
		Long:    "Fetch Confluence Data Center space metadata (name, type, status, homepage, labels, URL, and plain-text description) by space key (including personal ~username keys) or space URL. Supports --json and -o FILE.",
		Example: "  atlctl wiki space get DEV\n  atlctl wiki space get '~jdoe'\n  atlctl wiki space get https://wiki.example.com/display/DEV\n  atlctl wiki space get DEV --json -o space.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, _, cc, target, err := a.resolveWikiSpace(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			space, err := cc.GetSpace(cmd.Context(), target.SpaceKey)
			if err != nil {
				return err
			}
			if space.Labels == nil {
				space.Labels = []string{}
			}

			w := a.writer()
			if a.flags.Output != "" {
				var content string
				if w.JSON {
					b, merr := output.MarshalEnvelopeIndented(res.ProfileName, res.InstanceURL, space)
					if merr != nil {
						return merr
					}
					content = string(b)
				} else {
					content = formatWikiSpaceGetText(res, space)
				}
				return w.WriteToFile(a.flags.Output, content, res.ProfileName, res.InstanceURL)
			}
			if w.JSON {
				return w.WriteJSON(res.ProfileName, res.InstanceURL, space)
			}
			return w.WriteText(formatWikiSpaceGetText(res, space))
		},
	}
}

func formatWikiSpaceGetText(res profile.Resolved, sp *confluence.SpaceDetails) string {
	var b strings.Builder
	b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
	b.WriteByte('\n')
	fmt.Fprintf(&b, "Space %s: %s\n", sp.Key, sp.Name)
	fmt.Fprintf(&b, "Type: %s | Status: %s\n", dashIfEmpty(sp.Type), dashIfEmpty(sp.Status))
	fmt.Fprintf(&b, "Homepage: %s\n", formatSpaceHomepage(sp.Homepage))
	labelStr := "—"
	if len(sp.Labels) > 0 {
		labelStr = strings.Join(sp.Labels, ", ")
	}
	fmt.Fprintf(&b, "Labels: %s\n", labelStr)
	fmt.Fprintf(&b, "URL: %s\n", sp.URL)
	if strings.TrimSpace(sp.Description) == "" {
		b.WriteString("Description: —\n")
	} else {
		desc := strings.ReplaceAll(sp.Description, "\r\n", "\n")
		b.WriteString("---\n")
		b.WriteString(desc)
		if !strings.HasSuffix(desc, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}
