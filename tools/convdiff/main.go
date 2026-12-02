// Command convdiff is a dev-only harness (§16.3) that compares atlctl's
// Confluence XHTML -> Markdown converter against upstream mcp-atlassian==0.24.8
// on a local, gitignored corpus directory (.local/corpus).
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zinin/atlctl/internal/convert"
	"github.com/zinin/atlctl/internal/safety"
)

type convDiffOptions struct {
	CorpusDir    string
	BaseURL      string
	SpaceKey     string
	UpstreamArgv []string
	MaxDiffLines int
	Out          io.Writer
	Err          io.Writer
}

type convDiffSummary struct {
	Total     int
	Identical int
	Different int
	Errors    int
}

func main() {
	corpus := flag.String("corpus", ".local/corpus", "Directory containing .xml/.storage Confluence storage files")
	baseURL := flag.String("base-url", "https://wiki.example.com", "Confluence base URL passed to converters")
	spaceKey := flag.String("space-key", "DEV", "Default space key passed to converters")
	upstreamCmd := flag.String("upstream-cmd", "uvx --from mcp-atlassian==0.24.8 python tools/convdiff/upstream.py", "Whitespace-separated command running upstream converter (stdin XHTML -> stdout Markdown)")
	maxDiffLines := flag.Int("max-diff-lines", 200, "Maximum unified diff lines printed per file")
	flag.Parse()

	argv := strings.Fields(*upstreamCmd)
	if len(argv) == 0 {
		fmt.Fprintln(os.Stderr, "error: --upstream-cmd must not be empty")
		os.Exit(2)
	}

	summary, err := runConvDiff(convDiffOptions{
		CorpusDir:    *corpus,
		BaseURL:      *baseURL,
		SpaceKey:     *spaceKey,
		UpstreamArgv: argv,
		MaxDiffLines: *maxDiffLines,
		Out:          os.Stdout,
		Err:          os.Stderr,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if summary.Errors > 0 {
		os.Exit(1)
	}
}

func runConvDiff(opts convDiffOptions) (convDiffSummary, error) {
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	if opts.Err == nil {
		opts.Err = io.Discard
	}
	if opts.MaxDiffLines <= 0 {
		opts.MaxDiffLines = 200
	}

	entries, err := os.ReadDir(opts.CorpusDir)
	if err != nil {
		return convDiffSummary{}, fmt.Errorf("read corpus dir %s: %w", opts.CorpusDir, err)
	}

	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext == ".xml" || ext == ".storage" {
			files = append(files, e.Name())
		}
	}
	slices.Sort(files)

	var sum convDiffSummary
	for _, name := range files {
		sum.Total++
		fullPath := filepath.Join(opts.CorpusDir, name)
		rawBytes, err := os.ReadFile(fullPath)
		if err != nil {
			sum.Errors++
			_, _ = fmt.Fprintf(opts.Err, "[ERR] %s: read file: %v\n", name, err)
			continue
		}
		raw := string(rawBytes)
		pageID := inferPageID(name)

		toMDOpts := convert.StorageToMarkdownOptions{
			BaseURL:  opts.BaseURL,
			SpaceKey: opts.SpaceKey,
			PageID:   pageID,
		}
		atlctlMD, err := convert.StorageToMarkdown(raw, toMDOpts)
		if err != nil {
			sum.Errors++
			_, _ = fmt.Fprintf(opts.Err, "[ERR] %s: atlctl StorageToMarkdown: %v\n", name, err)
			continue
		}

		ed, edErr := convert.CheckMarkdownEditable(raw, toMDOpts, convert.MarkdownToStorageOptions{
			BaseURL: opts.BaseURL,
			PageID:  pageID,
		})
		edLabel := "editable=yes"
		if edErr != nil {
			edLabel = fmt.Sprintf("editable=error (%v)", edErr)
		} else if !ed.Editable {
			edLabel = fmt.Sprintf("editable=no (%s)", strings.Join(ed.Reasons, ", "))
		}

		upstreamMD, err := invokeUpstream(opts.UpstreamArgv, raw, opts.BaseURL, opts.SpaceKey)
		if err != nil {
			sum.Errors++
			_, _ = fmt.Fprintf(opts.Err, "[ERR] %s: upstream converter: %v\n", name, err)
			continue
		}

		normUp := strings.TrimSpace(strings.ReplaceAll(upstreamMD, "\r\n", "\n"))
		normAtl := strings.TrimSpace(strings.ReplaceAll(atlctlMD, "\r\n", "\n"))
		if normUp == normAtl {
			sum.Identical++
			_, _ = fmt.Fprintf(opts.Out, "[OK]   %s (%s)\n", name, edLabel)
			continue
		}

		sum.Different++
		diffText, added, removed, _ := safety.UnifiedDiff("upstream/"+name, "atlctl/"+name, normUp+"\n", normAtl+"\n", opts.MaxDiffLines)
		_, _ = fmt.Fprintf(opts.Out, "[DIFF] %s (+%d -%d lines; %s)\n%s\n", name, added, removed, edLabel, diffText)
	}

	_, _ = fmt.Fprintf(opts.Out, "Summary: total=%d identical=%d different=%d errors=%d\n",
		sum.Total, sum.Identical, sum.Different, sum.Errors)
	return sum, nil
}

func invokeUpstream(argv []string, storage, baseURL, spaceKey string) (string, error) {
	if len(argv) == 0 {
		return "", fmt.Errorf("empty upstream command")
	}
	cmd := exec.Command(argv[0], argv[1:]...) //nolint:gosec // dev-only corpus comparison tool
	cmd.Stdin = strings.NewReader(storage)
	cmd.Env = append(os.Environ(),
		"CONVDIFF_BASE_URL="+baseURL,
		"CONVDIFF_SPACE_KEY="+spaceKey,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

func inferPageID(filename string) string {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	parts := strings.FieldsFunc(base, func(r rune) bool { return r == '-' || r == '_' })
	if len(parts) > 0 && isAllDigits(parts[0]) {
		return parts[0]
	}
	return "0"
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
