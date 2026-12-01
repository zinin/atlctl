package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/confluence"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/jira"
	"github.com/zinin/atlctl/internal/output"
	"github.com/zinin/atlctl/internal/profile"
	"github.com/zinin/atlctl/internal/safety"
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

func (a *app) cwd() string {
	if a.rt != nil && a.rt.Getwd != nil {
		if d, err := a.rt.Getwd(); err == nil {
			return d
		}
	}
	d, _ := os.Getwd()
	return d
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

func (a *app) writer() *output.Writer {
	return &output.Writer{
		Out:  a.rt.Out,
		Err:  a.rt.Err,
		JSON: a.flags.JSON,
	}
}

func (a *app) configPath() (string, error) {
	return config.ResolveConfigPath(a.flags.Config, a.rt.LookupEnv)
}

func (a *app) loadConfig() (*config.Config, error) {
	if cfg, ok, err := config.LoadFromEnv(a.rt.LookupEnv); ok {
		return cfg, err
	}
	p, err := a.configPath()
	if err != nil {
		return nil, output.WrapError(output.ExitConfig, "config_path_error", err.Error(), "", err)
	}
	return config.Load(p)
}

func (a *app) loadConfigOrEmpty() (*config.Config, error) {
	p, err := a.configPath()
	if err != nil {
		return nil, output.WrapError(output.ExitConfig, "config_path_error", err.Error(), "", err)
	}
	return config.LoadOrEmpty(p)
}

func (a *app) newHTTPClient(instanceURL string, inst config.Instance) (*httpx.Client, error) {
	return httpx.New(httpx.Options{
		BaseURL:  instanceURL,
		Token:    inst.Token,
		CAFile:   inst.CAFile,
		Insecure: inst.Insecure,
		Timeout:  a.flags.Timeout,
		Debug:    a.effectiveDebug(),
		DebugOut: a.rt.Err,
		WarnOut:  a.rt.Err,
	})
}

func (a *app) jiraClient(hc any) *jira.Client {
	return jira.New(hc.(*httpx.Client))
}

func (a *app) confluenceClient(hc any) *confluence.Client {
	return confluence.New(hc.(*httpx.Client))
}

func (a *app) newResolver(cfg *config.Config) *profile.Resolver {
	cachePath, _ := config.DefaultCachePath(a.rt.LookupEnv)
	cache, _ := profile.LoadProjectCache(cachePath)
	return &profile.Resolver{
		Cfg:     cfg,
		Cache:   cache,
		WarnOut: a.rt.Err,
		FetchProjects: func(ctx context.Context, instanceURL string, inst config.Instance) ([]string, error) {
			hc, err := a.newHTTPClient(instanceURL, inst)
			if err != nil {
				return nil, err
			}
			return jira.New(hc).Projects(ctx)
		},
	}
}

func (a *app) logDebugResolved(res profile.Resolved) {
	if a.effectiveDebug() && a.rt.Err != nil {
		_, _ = fmt.Fprintf(a.rt.Err, "debug: resolved profile=%s instance=%s rule=%s (%s)\n",
			res.ProfileName, res.InstanceURL, res.Rule, res.Detail)
	}
}

func (a *app) journal() *safety.Journal {
	p, err := config.DefaultJournalPath(a.rt.LookupEnv)
	if err != nil {
		return nil
	}
	return &safety.Journal{Path: p}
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

	root.AddCommand(
		newVersionCmd(a),
		newProfileCmd(a),
		newAuthCmd(a),
		newConfigCmd(a),
		newDoctorCmd(a),
		newJiraCmd(a),
		newWikiCmd(a),
	)
	root.InitDefaultCompletionCmd()
	return root
}

// Execute runs atlctl with args and returns the process exit code.
func Execute(args []string) int {
	return ExecuteWithRuntime(DefaultRuntime(), args)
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
	var ce *output.CLIError
	if !errors.As(err, &ce) && isCobraUsageError(err) {
		err = output.WrapError(output.ExitUsage, "invalid_usage", err.Error(), "run with --help to see usage", err)
	}
	jsonFlag, _ := cmd.PersistentFlags().GetBool("json")
	w := &output.Writer{Out: rt.Out, Err: rt.Err, JSON: jsonFlag}
	w.WriteError(err)
	return output.ExitCodeOf(err)
}

func isCobraUsageError(err error) bool {
	msg := err.Error()
	for _, prefix := range []string{
		"unknown command ",
		"unknown flag:",
		"unknown shorthand flag:",
		"accepts ",
		"requires at least ",
		"required flag(s)",
		"invalid argument ",
	} {
		if strings.Contains(msg, prefix) {
			return true
		}
	}
	return false
}
