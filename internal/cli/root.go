package cli

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/output"
)

// Runtime encapsulates I/O and environment dependencies for CLI commands.
type Runtime struct {
	In        io.Reader
	Out       io.Writer
	Err       io.Writer
	Getwd     func() (string, error)
	LookupEnv func(string) (string, bool)
}

// DefaultRuntime returns a Runtime wired to the process's stdio and environment.
func DefaultRuntime() *Runtime {
	return &Runtime{
		In:        os.Stdin,
		Out:       os.Stdout,
		Err:       os.Stderr,
		Getwd:     os.Getwd,
		LookupEnv: os.LookupEnv,
	}
}

// GlobalFlags holds flags shared across all commands.
type GlobalFlags struct {
	Profile string
	Config  string
	JSON    bool
	Output  string
	Yes     bool
	Debug   bool
	Timeout time.Duration
}

type app struct {
	rt    *Runtime
	flags GlobalFlags
}

func (a *app) env(key string) string {
	if a.rt == nil || a.rt.LookupEnv == nil {
		return ""
	}
	v, _ := a.rt.LookupEnv(key)
	return v
}

func (a *app) effectiveProfile() string {
	if a.flags.Profile != "" {
		return a.flags.Profile
	}
	return strings.TrimSpace(a.env("ATLCTL_PROFILE"))
}

func (a *app) effectiveDebug() bool {
	if a.flags.Debug {
		return true
	}
	v := strings.TrimSpace(a.env("ATLCTL_DEBUG"))
	return v == "1" || strings.EqualFold(v, "true")
}

// NewRootCmd builds the root Cobra command tree with all global flags.
func NewRootCmd(rt *Runtime) *cobra.Command {
	if rt == nil {
		rt = DefaultRuntime()
	}
	a := &app{rt: rt}

	root := &cobra.Command{
		Use:           "atlctl",
		Short:         "CLI for Jira and Confluence Data Center",
		Long:          "atlctl is a multi-instance CLI for Jira and Confluence Data Center built for coding agents and humans.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetIn(rt.In)
	root.SetOut(rt.Out)
	root.SetErr(rt.Err)
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return output.WrapError(output.ExitUsage, "invalid_flags", err.Error(), "run with --help to see valid flags", err)
	})

	pf := root.PersistentFlags()
	pf.StringVar(&a.flags.Profile, "profile", "", "Explicit profile name (overrides ATLCTL_PROFILE)")
	pf.StringVar(&a.flags.Config, "config", "", "Path to config file (overrides ATLCTL_CONFIG)")
	pf.BoolVar(&a.flags.JSON, "json", false, "Output structured JSON")
	pf.StringVarP(&a.flags.Output, "output", "o", "", "Write output to FILE (not '-')")
	pf.BoolVarP(&a.flags.Yes, "yes", "y", false, "Apply write operation (without --yes, preview only)")
	pf.BoolVar(&a.flags.Debug, "debug", false, "Print request diagnostics to stderr (overrides ATLCTL_DEBUG=1)")
	pf.DurationVar(&a.flags.Timeout, "timeout", 60*time.Second, "API call timeout")

	root.AddCommand(newVersionCmd(a))
	root.InitDefaultCompletionCmd()
	return root
}

func (a *app) writer() *output.Writer {
	return &output.Writer{
		Out:  a.rt.Out,
		Err:  a.rt.Err,
		JSON: a.flags.JSON,
	}
}

// Execute runs atlctl with args and returns the process exit code.
func Execute(args []string) int {
	rt := DefaultRuntime()
	return ExecuteWithRuntime(rt, args)
}

// ExecuteWithRuntime runs atlctl with a custom Runtime and returns the exit code.
func ExecuteWithRuntime(rt *Runtime, args []string) int {
	if rt == nil {
		rt = DefaultRuntime()
	}
	cmd := NewRootCmd(rt)
	cmd.SetArgs(args)
	err := cmd.Execute()
	if err == nil {
		return output.ExitOK
	}
	jsonFlag, _ := cmd.PersistentFlags().GetBool("json")
	w := &output.Writer{Out: rt.Out, Err: rt.Err, JSON: jsonFlag}
	w.WriteError(err)
	return output.ExitCodeOf(err)
}
