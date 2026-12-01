package version

import (
	"fmt"
	"runtime"
)

// Build metadata injected via -ldflags.
var (
	Version = "0.1.0-dev"
	Commit  = "none"
	Date    = "unknown"
)

// Info describes the current atlctl build and runtime.
type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Date    string `json:"date"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Go      string `json:"go"`
}

// Current returns the build and runtime metadata for this binary.
func Current() Info {
	return Info{
		Version: Version,
		Commit:  Commit,
		Date:    Date,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Go:      runtime.Version(),
	}
}

// String formats Info in the CLI human-readable form.
func (i Info) String() string {
	return fmt.Sprintf("atlctl %s (commit %s, %s, %s/%s)", i.Version, i.Commit, i.Date, i.OS, i.Arch)
}

// UserAgent returns the HTTP User-Agent header value for atlctl.
func UserAgent() string {
	return fmt.Sprintf("atlctl/%s (+https://github.com/zinin/atlctl)", Version)
}
