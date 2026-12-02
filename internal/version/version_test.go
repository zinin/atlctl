package version

import (
	"fmt"
	"runtime"
	"testing"
)

func TestVersionFormattingAndUserAgent(t *testing.T) {
	origV, origC, origD := Version, Commit, Date
	t.Cleanup(func() { Version, Commit, Date = origV, origC, origD })
	Version, Commit, Date = "0.1.0", "abc1234", "2026-12-10"

	info := Current()
	if info.Version != "0.1.0" || info.Commit != "abc1234" || info.Date != "2026-12-10" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH || info.Go != runtime.Version() {
		t.Fatalf("unexpected runtime metadata: %+v", info)
	}
	want := fmt.Sprintf("atlctl 0.1.0 (commit abc1234, 2026-12-10, %s/%s)", runtime.GOOS, runtime.GOARCH)
	if got := info.String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
	if got := UserAgent(); got != "atlctl/0.1.0 (+https://github.com/zinin/atlctl)" {
		t.Fatalf("UserAgent() = %q", got)
	}
}
