package cli

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/confluence"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
	"github.com/zinin/atlctl/internal/safety"
)

func newWikiSpaceCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "space",
		Short: "Work with Confluence spaces",
		Long:  "List, inspect, create, and update Confluence Data Center global and personal spaces.",
	}
	cmd.AddCommand(
		newWikiSpaceListCmd(a),
		newWikiSpaceGetCmd(a),
		newWikiSpaceCreateCmd(a),
		newWikiSpaceUpdateCmd(a),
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

func (a *app) resolveWikiSpaceWithHomepage(ctx context.Context, rawSpace, rawHomepage string) (profile.Resolved, *config.Config, *confluence.Client, profile.ConfluenceSpaceTarget, profile.ConfluenceTarget, error) {
	spaceTarget, err := profile.ParseConfluenceSpaceTarget(rawSpace)
	if err != nil {
		return profile.Resolved{}, nil, nil, spaceTarget, profile.ConfluenceTarget{}, err
	}
	hpTarget, err := profile.ParseConfluenceTarget(rawHomepage)
	if err != nil {
		return profile.Resolved{}, nil, nil, spaceTarget, hpTarget, err
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return profile.Resolved{}, nil, nil, spaceTarget, hpTarget, err
	}
	resolver := a.newResolver(cfg)
	res1, err := resolver.Resolve(ctx, profile.ResolveRequest{
		Product:         profile.ProductConfluence,
		ExplicitProfile: a.effectiveProfile(),
		TargetURL:       spaceTarget.RawURL,
		CWD:             a.cwd(),
	})
	if err != nil {
		return profile.Resolved{}, nil, nil, spaceTarget, hpTarget, err
	}
	if hpTarget.RawURL != "" {
		res2, err := resolver.Resolve(ctx, profile.ResolveRequest{
			Product:         profile.ProductConfluence,
			ExplicitProfile: a.effectiveProfile(),
			TargetURL:       hpTarget.RawURL,
			CWD:             a.cwd(),
		})
		if err != nil {
			return profile.Resolved{}, nil, nil, spaceTarget, hpTarget, err
		}
		if res2.InstanceURL != res1.InstanceURL {
			return profile.Resolved{}, nil, nil, spaceTarget, hpTarget, output.NewError(
				output.ExitConfig,
				"cross_instance_homepage",
				fmt.Sprintf("space and homepage belong to different Confluence instances (%s vs %s); cannot set a homepage from another instance",
					config.DisplayHost(res1.InstanceURL), config.DisplayHost(res2.InstanceURL)),
				"verify both the space and homepage page belong to the same Confluence instance",
			)
		}
	}
	a.logDebugResolved(res1)
	if err := profile.RequireToken(res1); err != nil {
		return profile.Resolved{}, nil, nil, spaceTarget, hpTarget, err
	}
	hc, err := a.newHTTPClient(res1.InstanceURL, res1.Instance)
	if err != nil {
		return profile.Resolved{}, nil, nil, spaceTarget, hpTarget, err
	}
	return res1, cfg, a.confluenceClient(hc), spaceTarget, hpTarget, nil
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

func newWikiSpaceCreateCmd(a *app) *cobra.Command {
	var keyFlag, nameFlag, descFlag, descFileFlag string
	var privateFlag bool

	cmd := &cobra.Command{
		Use:     "create",
		Short:   "Create a new Confluence space (preview unless --yes)",
		Long:    "Create a public (POST /rest/api/space) or private (--private, POST /rest/api/space/_private) Confluence Data Center space. Validates the space key (1..255 ASCII letters or digits), checks that the space does not already exist (exit 6), previews changes without --yes (exit 10), and returns the created homepage ID.",
		Example: "  atlctl wiki space create --key DEV --name 'Development' --description 'Team docs'\n  atlctl wiki space create --key PRIV --name 'Private Docs' --private --yes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			key := strings.TrimSpace(keyFlag)
			if err := confluence.ValidateNewSpaceKey(key); err != nil {
				return err
			}
			name := strings.TrimSpace(nameFlag)
			if name == "" {
				return output.NewError(output.ExitUsage, "missing_name", "--name is required", "")
			}
			if cmd.Flags().Changed("description-file") && strings.TrimSpace(descFileFlag) == "" {
				return output.NewError(output.ExitUsage, "invalid_description_file",
					"--description-file must not be empty", "pass a file path, or '-' to read from stdin")
			}
			desc, _, err := readTextInput(descFlag, cmd.Flags().Changed("description"), descFileFlag, false, "description", a.rt.In)
			if err != nil {
				return err
			}
			if !utf8.ValidString(desc) {
				return output.NewError(output.ExitUsage, "invalid_utf8",
					"description input is not valid UTF-8", "save the file as UTF-8")
			}

			res, _, cc, _, err := a.resolveWiki(cmd.Context(), "")
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			existing, err := cc.GetSpace(cmd.Context(), key)
			if err == nil {
				return output.NewError(
					output.ExitConflict,
					"space_already_exists",
					fmt.Sprintf("space %s (%s) already exists", existing.Key, existing.Name),
					"choose a different --key",
				)
			}
			if output.ExitCodeOf(err) != output.ExitNotFound {
				return err
			}

			op := fmt.Sprintf("create space %s (%s)", key, name)
			visibility := "public"
			if privateFlag {
				op = fmt.Sprintf("create private space %s (%s)", key, name)
				visibility = "private"
			}
			var previewBody strings.Builder
			fmt.Fprintf(&previewBody, "Key: %s | Name: %s | Visibility: %s\n", key, name, visibility)
			if desc != "" {
				previewBody.WriteString(formatQuotedBody("Description", desc))
			}

			return a.executeWrite(
				res, "wiki space create", key,
				output.PreviewData{
					Operation: op,
					Target:    map[string]any{"key": key, "name": name, "private": privateFlag},
					Changes:   map[string]any{"key": key, "name": name, "private": privateFlag, "description": desc},
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				func() (any, map[string]any, func() string, error) {
					created, err := cc.CreateSpace(cmd.Context(), key, name, desc, privateFlag)
					if err != nil {
						return nil, nil, nil, err
					}
					homepageID := ""
					if created.Homepage != nil {
						homepageID = strings.TrimSpace(created.Homepage.ID)
					}
					result := map[string]any{
						"key":      created.Key,
						"name":     created.Name,
						"type":     created.Type,
						"private":  privateFlag,
						"homepage": created.Homepage,
						"url":      created.URL,
					}
					details := map[string]any{
						"space_key":   created.Key,
						"private":     privateFlag,
						"homepage_id": homepageID,
					}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						verb := "Created space"
						if privateFlag {
							verb = "Created private space"
						}
						fmt.Fprintf(&b, "%s %s: %s\n", verb, created.Key, created.Name)
						fmt.Fprintf(&b, "Homepage: %s\n", formatSpaceHomepage(created.Homepage))
						fmt.Fprintf(&b, "URL: %s\n", created.URL)
						return b.String()
					}
					return result, details, render, nil
				},
			)
		},
	}

	cmd.Flags().StringVar(&keyFlag, "key", "", "Space key (1..255 ASCII letters or digits, required)")
	cmd.Flags().StringVar(&nameFlag, "name", "", "Space display name (required)")
	cmd.Flags().StringVar(&descFlag, "description", "", "Plain-text space description")
	cmd.Flags().StringVar(&descFileFlag, "description-file", "", "Read plain-text space description from FILE ('-' for stdin)")
	cmd.Flags().BoolVar(&privateFlag, "private", false, "Create a private space (POST /rest/api/space/_private)")
	return cmd
}

func newWikiSpaceUpdateCmd(a *app) *cobra.Command {
	var nameFlag, descFlag, descFileFlag, homepageFlag string

	cmd := &cobra.Command{
		Use:     "update TARGET",
		Short:   "Update Confluence space metadata (preview unless --yes)",
		Long:    "Update a Confluence Data Center space's name, plain-text description, and/or designated homepage via PUT /rest/api/space/{key}. Preserves existing description when --description/--description-file is omitted, prints 'No changes.' (exit 0) when unchanged, and previews a diff without --yes (exit 10).",
		Example: "  atlctl wiki space update DEV --name 'Engineering'\n  atlctl wiki space update DEV --description-file desc.txt --homepage 123456 --yes\n  atlctl wiki space update '~jdoe' --description '' --yes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("description-file") && strings.TrimSpace(descFileFlag) == "" {
				return output.NewError(output.ExitUsage, "invalid_description_file",
					"--description-file must not be empty", "pass a file path, or '-' to read from stdin")
			}
			hasName := cmd.Flags().Changed("name")
			hasDescInline := cmd.Flags().Changed("description")
			hasDesc := hasDescInline || strings.TrimSpace(descFileFlag) != ""
			hasHomepage := cmd.Flags().Changed("homepage")

			if !hasName && !hasDesc && !hasHomepage {
				return output.NewError(output.ExitUsage, "no_updates",
					"specify at least one of --name, --description/--description-file, or --homepage", "")
			}

			var trimmedName string
			if hasName {
				trimmedName = strings.TrimSpace(nameFlag)
				if trimmedName == "" {
					return output.NewError(output.ExitUsage, "invalid_name", "--name must not be empty", "")
				}
			}
			var trimmedHomepage string
			if hasHomepage {
				trimmedHomepage = strings.TrimSpace(homepageFlag)
				if trimmedHomepage == "" {
					return output.NewError(output.ExitUsage, "invalid_homepage", "--homepage must not be empty", "")
				}
			}

			desc, hasDesc, err := readTextInput(descFlag, hasDescInline, descFileFlag, false, "description", a.rt.In)
			if err != nil {
				return err
			}
			if hasDesc && !utf8.ValidString(desc) {
				return output.NewError(output.ExitUsage, "invalid_utf8",
					"description input is not valid UTF-8", "save the file as UTF-8")
			}

			var (
				res         profile.Resolved
				cc          *confluence.Client
				spaceTarget profile.ConfluenceSpaceTarget
				hpTarget    profile.ConfluenceTarget
			)
			if hasHomepage {
				res, _, cc, spaceTarget, hpTarget, err = a.resolveWikiSpaceWithHomepage(cmd.Context(), args[0], trimmedHomepage)
			} else {
				res, _, cc, spaceTarget, err = a.resolveWikiSpace(cmd.Context(), args[0])
			}
			if err != nil {
				return err
			}
			if err := safety.CheckReadOnly(res.Instance, res.InstanceURL); err != nil {
				return err
			}

			cur, err := cc.GetSpace(cmd.Context(), spaceTarget.SpaceKey)
			if err != nil {
				return err
			}
			spaceKey := cur.Key

			curHomepageID := ""
			curHomepageTitle := ""
			if cur.Homepage != nil {
				curHomepageID = strings.TrimSpace(cur.Homepage.ID)
				curHomepageTitle = strings.TrimSpace(cur.Homepage.Title)
			}

			newHomepageID := curHomepageID
			newHomepageTitle := curHomepageTitle
			if hasHomepage {
				hpPage, err := a.fetchWikiPage(cmd.Context(), cc, hpTarget, 0)
				if err != nil {
					return err
				}
				if err := requirePageContent(hpPage); err != nil {
					return err
				}
				if !strings.EqualFold(strings.TrimSpace(hpPage.Space.Key), strings.TrimSpace(spaceKey)) {
					return output.NewError(
						output.ExitUsage,
						"homepage_wrong_space",
						fmt.Sprintf("page %s (%s) belongs to space %s, not %s", hpPage.ID, hpPage.Title, hpPage.Space.Key, spaceKey),
						fmt.Sprintf("choose a page in space %s as the homepage", spaceKey),
					)
				}
				newHomepageID = strings.TrimSpace(hpPage.ID)
				newHomepageTitle = strings.TrimSpace(hpPage.Title)
			}

			newName := cur.Name
			if hasName {
				newName = trimmedName
			}
			newDesc := cur.Description
			if hasDesc {
				newDesc = desc
			}

			nameChanged := newName != cur.Name
			descChanged := newDesc != cur.Description
			homepageChanged := newHomepageID != curHomepageID

			op := fmt.Sprintf("update space %s (%s)", spaceKey, cur.Name)
			targetData := map[string]any{"key": spaceKey, "name": cur.Name}

			if !nameChanged && !descChanged && !homepageChanged {
				w := a.writer()
				if w.JSON {
					return w.WriteJSON(res.ProfileName, res.InstanceURL, safety.WriteResult{
						Operation: op,
						Target:    targetData,
						Result:    map[string]any{"key": spaceKey, "changed": false},
						Journal:   false,
					})
				}
				return w.WriteText(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)) + "\nNo changes.\n")
			}

			changes := map[string]any{}
			var changedFields []string
			var previewBody strings.Builder

			if nameChanged {
				changedFields = append(changedFields, "name")
				fmt.Fprintf(&previewBody, "Name: %s -> %s\n", cur.Name, newName)
				changes["name"] = newName
			}
			if homepageChanged {
				changedFields = append(changedFields, "homepage")
				oldHP := formatSpaceHomepage(cur.Homepage)
				newHP := formatSpaceHomepage(&confluence.SpaceHomepage{ID: newHomepageID, Title: newHomepageTitle})
				fmt.Fprintf(&previewBody, "Homepage: %s -> %s\n", oldHP, newHP)
				changes["homepage_id"] = newHomepageID
			}
			if descChanged {
				changedFields = append(changedFields, "description")
				diffText, added, removed, _ := safety.UnifiedDiff("current (description)", "new (description)", cur.Description, newDesc, safety.DefaultDiffMaxLines)
				if diffText != "" {
					previewBody.WriteString(diffText)
				} else {
					previewBody.WriteString("(description whitespace/newline change)\n")
					changes["description_whitespace_change"] = true
				}
				changes["description_diff"] = diffText
				changes["added_lines"] = added
				changes["removed_lines"] = removed
			}

			changedHomepageID := ""
			if homepageChanged {
				changedHomepageID = newHomepageID
			}

			return a.executeWrite(
				res, "wiki space update", spaceKey,
				output.PreviewData{
					Operation: op,
					Target:    targetData,
					Changes:   changes,
					Warnings:  []string{},
				},
				func() string {
					return output.RenderPreviewText(res.ProfileName, config.DisplayHost(res.InstanceURL), op, previewBody.String(), nil)
				},
				func() (any, map[string]any, func() string, error) {
					updated, err := cc.UpdateSpace(cmd.Context(), spaceKey, newName, newDesc, changedHomepageID)
					if err != nil {
						return nil, nil, nil, err
					}
					if updated.Homepage == nil && newHomepageID != "" {
						updated.Homepage = &confluence.SpaceHomepage{
							ID:    newHomepageID,
							Title: newHomepageTitle,
						}
					} else if updated.Homepage != nil && strings.TrimSpace(updated.Homepage.Title) == "" && strings.TrimSpace(updated.Homepage.ID) == newHomepageID {
						updated.Homepage.Title = newHomepageTitle
					}
					result := map[string]any{
						"key":      updated.Key,
						"name":     updated.Name,
						"homepage": updated.Homepage,
						"url":      updated.URL,
					}
					details := map[string]any{
						"space_key": updated.Key,
						"fields":    changedFields,
					}
					render := func() string {
						var b strings.Builder
						b.WriteString(output.FormatHeader(res.ProfileName, config.DisplayHost(res.InstanceURL)))
						b.WriteByte('\n')
						fmt.Fprintf(&b, "Updated space %s: %s\n", updated.Key, updated.Name)
						fmt.Fprintf(&b, "Homepage: %s\n", formatSpaceHomepage(updated.Homepage))
						fmt.Fprintf(&b, "URL: %s\n", updated.URL)
						return b.String()
					}
					return result, details, render, nil
				},
			)
		},
	}

	cmd.Flags().StringVar(&nameFlag, "name", "", "New space display name")
	cmd.Flags().StringVar(&descFlag, "description", "", "New plain-text space description (pass \"\" to clear)")
	cmd.Flags().StringVar(&descFileFlag, "description-file", "", "Read new plain-text space description from FILE ('-' for stdin)")
	cmd.Flags().StringVar(&homepageFlag, "homepage", "", "New space homepage page ID, SPACE:Title, or URL")
	return cmd
}
