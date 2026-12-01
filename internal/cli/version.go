package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/version"
)

func newVersionCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Print atlctl version and build metadata",
		Long:    "Print the atlctl release version, git commit, build date, OS/architecture, and Go toolchain version. Use --json for structured machine-readable metadata.",
		Example: "  atlctl version\n  atlctl version --json",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			info := version.Current()
			if a.flags.JSON {
				enc := json.NewEncoder(a.rt.Out)
				enc.SetEscapeHTML(false)
				return enc.Encode(info)
			}
			_, err := fmt.Fprintln(a.rt.Out, info.String())
			return err
		},
	}
}
