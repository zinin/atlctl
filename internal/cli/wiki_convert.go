package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/convert"
	"github.com/zinin/atlctl/internal/output"
)

func newWikiConvertCmd(a *app) *cobra.Command {
	var toFlag, baseURLFlag, spaceFlag, pageIDFlag, jiraURLFlag string

	cmd := &cobra.Command{
		Use:   "convert [FILE]",
		Short: "Convert between Markdown and Confluence storage XHTML offline",
		Long: "Convert between GitHub Flavored Markdown and Confluence Data Center XHTML storage format locally without network access or authentication. " +
			"Reads from FILE or stdin (when FILE is omitted or '-'). " +
			"With explicit --profile, loads Confluence and Jira base URLs from local config.yaml without requiring a token (ignoring ATLCTL_PROFILE/ATLCTL_URL/ATLCTL_TOKEN/ATLCTL_PRODUCT). " +
			"Plain text stdout emits the raw converted output with no profile header; -o FILE writes the raw converted body atomically (0600) in both text and --json modes.",
		Example: "  atlctl wiki convert --to storage guide.md\n" +
			"  atlctl wiki convert --to storage guide.md -o page.xml\n" +
			"  atlctl wiki convert --to md page.xml --space DEV --base-url https://wiki.example.com\n" +
			"  cat guide.md | atlctl wiki convert --to storage --profile work",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			toFormat := strings.ToLower(strings.TrimSpace(toFlag))
			if toFormat != "storage" && toFormat != "md" {
				if strings.TrimSpace(toFlag) == "" {
					return output.NewError(output.ExitUsage, "invalid_to_format",
						"--to is required (use storage or md)", "")
				}
				return output.NewError(output.ExitUsage, "invalid_to_format",
					fmt.Sprintf("invalid --to %q (use storage or md)", toFlag), "")
			}

			inputPath := "-"
			if len(args) == 1 {
				if strings.TrimSpace(args[0]) == "" {
					return output.NewError(output.ExitUsage, "invalid_input_path",
						"input file path must not be empty", "")
				}
				inputPath = args[0]
			}

			baseURL := strings.TrimRight(strings.TrimSpace(baseURLFlag), "/")
			jiraURL := strings.TrimRight(strings.TrimSpace(jiraURLFlag), "/")
			spaceKey := strings.TrimSpace(spaceFlag)
			pageID := strings.TrimSpace(pageIDFlag)

			var profileName string
			if cmd.Flags().Changed("profile") {
				profName := strings.TrimSpace(a.flags.Profile)
				if profName == "" {
					return output.NewError(output.ExitUsage, "invalid_profile",
						"--profile must not be empty", "")
				}
				cfg, err := a.loadConfigFile()
				if err != nil {
					return err
				}
				prof, ok := cfg.Profiles[profName]
				if !ok {
					return output.NewError(output.ExitConfig, "profile_not_found",
						fmt.Sprintf("profile %q not found", profName),
						"run 'atlctl profile list' to see available profiles")
				}
				profileName = profName
				if !cmd.Flags().Changed("base-url") {
					baseURL = strings.TrimRight(strings.TrimSpace(prof.Confluence), "/")
				}
				if !cmd.Flags().Changed("jira-url") {
					jiraURL = strings.TrimRight(strings.TrimSpace(prof.Jira), "/")
				}
			}

			raw, err := readBoundedInput(inputPath, a.rt.In, "stdin")
			if err != nil {
				return err
			}

			var converted string
			switch toFormat {
			case "storage":
				if err := validateMarkdownInput(raw); err != nil {
					return err
				}
				converted, err = convert.MarkdownToStorage(raw, convert.MarkdownToStorageOptions{
					BaseURL: baseURL,
					PageID:  pageID,
				})
				if err != nil {
					return err
				}
				if err := validateStorageInput(converted); err != nil {
					return err
				}
			case "md":
				converted, err = convert.StorageToMarkdown(raw, convert.StorageToMarkdownOptions{
					BaseURL:     baseURL,
					JiraBaseURL: jiraURL,
					SpaceKey:    spaceKey,
					PageID:      pageID,
				})
				if err != nil {
					return err
				}
			}

			w := a.writer()
			if a.flags.Output != "" {
				return w.WriteToFile(a.flags.Output, converted, profileName, baseURL)
			}
			if w.JSON {
				return w.WriteJSON(profileName, baseURL, map[string]any{
					"format": toFormat,
					"value":  converted,
					"bytes":  len(converted),
				})
			}
			out := converted
			if out != "" && !strings.HasSuffix(out, "\n") {
				out += "\n"
			}
			return w.WriteText(out)
		},
	}

	cmd.Flags().StringVar(&toFlag, "to", "", "Target format: storage or md (required)")
	cmd.Flags().StringVar(&baseURLFlag, "base-url", "", "Confluence base URL for page and attachment link resolution")
	cmd.Flags().StringVar(&spaceFlag, "space", "", "Default Confluence space key (used with --to md)")
	cmd.Flags().StringVar(&pageIDFlag, "page-id", "", "Confluence page ID for legacy /download/attachments/ URL resolution")
	cmd.Flags().StringVar(&jiraURLFlag, "jira-url", "", "Jira base URL for rendering Jira issue macros (used with --to md)")
	return cmd
}
