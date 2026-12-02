package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConvDiffStubHelper(t *testing.T) {
	if os.Getenv("ATLCTL_CONVDIFF_STUB") != "1" {
		return
	}
	in, _ := io.ReadAll(os.Stdin)
	if strings.Contains(string(in), "Same") {
		_, _ = io.WriteString(os.Stdout, "Same text")
	} else {
		_, _ = io.WriteString(os.Stdout, "Upstream different output")
	}
	os.Exit(0)
}

func TestConvDiffComparesCorpusWithStubUpstream(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "01_same.xml"), []byte("<p>Same text</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "02_diff.storage"), []byte("<p>Changed text</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored.txt"), []byte("skip me"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ATLCTL_CONVDIFF_STUB", "1")
	var out, errBuf bytes.Buffer
	summary, err := runConvDiff(convDiffOptions{
		CorpusDir:    dir,
		BaseURL:      "https://wiki.example.com",
		SpaceKey:     "DEV",
		UpstreamArgv: []string{os.Args[0], "-test.run=^TestConvDiffStubHelper$"},
		MaxDiffLines: 100,
		Out:          &out,
		Err:          &errBuf,
	})
	if err != nil {
		t.Fatalf("runConvDiff: %v (stderr=%s)", err, errBuf.String())
	}
	if summary.Total != 2 || summary.Identical != 1 || summary.Different != 1 || summary.Errors != 0 {
		t.Fatalf("unexpected summary: %+v\nout:\n%s", summary, out.String())
	}
	if !strings.Contains(out.String(), "02_diff.storage") || !strings.Contains(out.String(), "-Upstream different output") || !strings.Contains(out.String(), "+Changed text") {
		t.Fatalf("expected unified diff for 02_diff.storage in output:\n%s", out.String())
	}
}
