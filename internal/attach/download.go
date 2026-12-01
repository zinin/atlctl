// Download streaming, size verification, and Confluence JPEG rebuilt handling adapted
// from atlassian-scout (scripts/atlassian_attachments/client.py:422-495, MIT License).
package attach

import (
	"context"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

const maxDownloadWorkers = 4

// Item describes an attachment from Jira or Confluence ready for listing or download.
type Item struct {
	ID       string
	Filename string
	MIMEType string
	Size     int64
	URL      string
	Created  string
	Author   string
	Version  int
	PageID   string
	IsWiki   bool
}

// FileResult records the outcome for one attachment download (§9.4).
type FileResult struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	MIMEType string `json:"mime_type,omitempty"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
}

// DownloadResult summarizes a batch attachment download (§9.4).
type DownloadResult struct {
	Dir   string       `json:"dir"`
	Files []FileResult `json:"files"`
}

// DownloadOptions controls attachment download behavior (§13.1).
type DownloadOptions struct {
	Dir         string
	BaseDir     string
	Selectors   []string
	Only        string
	Force       bool
	Concurrency int
	Windows     bool
	FoldNames   bool
	// NameScope is the unfiltered attachment list for the target used to compute
	// stable collision names across full and selective downloads.
	NameScope []Item
}

// Filter selects items by exact ID/filename selectors and --only MIME/extension filters (§13.1).
func Filter(items []Item, selectors []string, only string) ([]Item, error) {
	selected := items
	if len(selectors) > 0 {
		ordered := make([]string, 0, len(selectors))
		want := make(map[string]struct{}, len(selectors))
		for _, s := range selectors {
			if s = strings.TrimSpace(s); s != "" {
				if _, dup := want[s]; !dup {
					want[s] = struct{}{}
					ordered = append(ordered, s)
				}
			}
		}
		if len(want) > 0 {
			matched := make(map[string]bool, len(want))
			var filtered []Item
			for _, it := range selected {
				_, idMatch := want[it.ID]
				_, nameMatch := want[it.Filename]
				if idMatch {
					matched[it.ID] = true
				}
				if nameMatch {
					matched[it.Filename] = true
				}
				if idMatch || nameMatch {
					filtered = append(filtered, it)
				}
			}
			var unmatched []string
			for _, s := range ordered {
				if !matched[s] {
					unmatched = append(unmatched, s)
				}
			}
			if len(unmatched) > 0 {
				return nil, output.NewError(
					output.ExitNotFound,
					"attachment_not_found",
					fmt.Sprintf("no attachment matches: %s", strings.Join(unmatched, ", ")),
					"list attachments with the corresponding 'attachment list' command and use an exact ID or file name",
				)
			}
			selected = filtered
		}
	}
	if strings.TrimSpace(only) == "" {
		return selected, nil
	}
	var mimePrefixes, exts []string
	for _, raw := range strings.Split(only, ",") {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == "" {
			continue
		}
		if strings.HasPrefix(tok, ".") {
			exts = append(exts, tok)
		} else {
			mimePrefixes = append(mimePrefixes, tok)
		}
	}
	if len(mimePrefixes) == 0 && len(exts) == 0 {
		return selected, nil
	}
	var out []Item
	for _, it := range selected {
		lowMIME := strings.ToLower(it.MIMEType)
		lowName := strings.ToLower(it.Filename)
		matched := false
		for _, p := range mimePrefixes {
			if strings.HasPrefix(lowMIME, p) {
				matched = true
				break
			}
		}
		if !matched {
			for _, ext := range exts {
				if strings.HasSuffix(lowName, ext) {
					matched = true
					break
				}
			}
		}
		if matched {
			out = append(out, it)
		}
	}
	return out, nil
}

// DownloadAll downloads items into opts.Dir with at most 4 concurrent workers.
// If any item fails, returns the partial DownloadResult alongside an ExitPartial (8) error.
func DownloadAll(ctx context.Context, client *httpx.Client, items []Item, opts DownloadOptions) (DownloadResult, error) {
	res := DownloadResult{Dir: opts.Dir, Files: []FileResult{}}
	if len(items) == 0 {
		return res, nil
	}

	base := opts.BaseDir
	if base == "" {
		base = opts.Dir
	}
	if err := ValidateTargetDir(base, opts.Dir); err != nil {
		return res, err
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return res, output.WrapError(output.ExitError, "mkdir_failed", fmt.Sprintf("create directory %s: %v", opts.Dir, err), "", err)
	}
	res.Files = make([]FileResult, len(items))

	windows := opts.Windows || runtime.GOOS == "windows"
	foldNames := opts.FoldNames || windows || runtime.GOOS == "darwin"

	scope := opts.NameScope
	if len(scope) == 0 {
		scope = items
	}
	ordered := make([]Item, len(scope))
	copy(ordered, scope)
	sort.SliceStable(ordered, func(i, j int) bool {
		return compareItemID(ordered[i].ID, ordered[j].ID) < 0
	})

	taken := make(map[string]struct{}, len(ordered)*2)
	reservedByID := make(map[string][]string, len(ordered))
	reservedNoID := make(map[string][]string)
	for _, it := range ordered {
		p := UniquePath(opts.Dir, it.Filename, it.ID, taken, foldNames, windows)
		if it.ID != "" {
			reservedByID[it.ID] = append(reservedByID[it.ID], p)
		} else {
			reservedNoID[it.Filename] = append(reservedNoID[it.Filename], p)
		}
	}

	dests := make([]string, len(items))
	for i, it := range items {
		if it.ID != "" && len(reservedByID[it.ID]) > 0 {
			dests[i] = reservedByID[it.ID][0]
			reservedByID[it.ID] = reservedByID[it.ID][1:]
		} else if it.ID == "" && len(reservedNoID[it.Filename]) > 0 {
			dests[i] = reservedNoID[it.Filename][0]
			reservedNoID[it.Filename] = reservedNoID[it.Filename][1:]
		} else {
			dests[i] = UniquePath(opts.Dir, it.Filename, it.ID, taken, foldNames, windows)
		}
	}

	workers := opts.Concurrency
	if workers <= 0 || workers > maxDownloadWorkers {
		workers = maxDownloadWorkers
	}
	if workers > len(items) {
		workers = len(items)
	}

	type job struct {
		idx  int
		item Item
		dest string
	}
	jobs := make(chan job, len(items))
	for i, it := range items {
		jobs <- job{idx: i, item: it, dest: dests[i]}
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				res.Files[j.idx] = downloadOne(ctx, client, j.item, j.dest, opts.Force)
			}
		}()
	}
	wg.Wait()

	failed := 0
	for _, f := range res.Files {
		if f.Status == "failed" {
			failed++
		}
	}
	if failed > 0 {
		return res, output.NewError(output.ExitPartial, "partial_download",
			fmt.Sprintf("%d of %d attachment(s) failed to download", failed, len(res.Files)),
			"check the table for per-file errors")
	}
	return res, nil
}

func downloadOne(ctx context.Context, client *httpx.Client, item Item, dest string, force bool) FileResult {
	fr := FileResult{
		ID:       item.ID,
		Filename: item.Filename,
		Path:     dest,
		Size:     item.Size,
		MIMEType: item.MIMEType,
	}
	if strings.TrimSpace(item.URL) == "" {
		fr.Status = "failed"
		fr.Error = "server did not provide a download URL"
		return fr
	}

	if fi, err := os.Lstat(dest); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			fr.Status = "failed"
			fr.Error = "destination path is a symlink"
			return fr
		}
		if fi.IsDir() {
			fr.Status = "failed"
			fr.Error = "destination path is a directory"
			return fr
		}
		if !force && item.Size > 0 && fi.Size() == item.Size {
			fr.Status = "skipped"
			return fr
		}
	}

	partialPath := filepath.Join(filepath.Dir(dest), PartialName(filepath.Base(dest)))
	sr, err := client.OpenStream(ctx, item.URL)
	if err != nil {
		fr.Status = "failed"
		fr.Error = err.Error()
		return fr
	}
	defer func() { _ = sr.Body.Close() }()

	if isUnexpectedHTML(sr.ContentType, item.MIMEType) {
		fr.Status = "failed"
		fr.Error = "server returned HTML (login page?)"
		return fr
	}

	pf, err := openPartialFile(partialPath)
	if err != nil {
		fr.Status = "failed"
		fr.Error = err.Error()
		return fr
	}
	removePartial := true
	defer func() {
		if removePartial {
			_ = os.Remove(partialPath)
		}
	}()

	written, copyErr := io.Copy(pf, sr.Body)
	closeErr := pf.Close()
	if copyErr != nil {
		fr.Status = "failed"
		fr.Error = fmt.Sprintf("stream failed after %d bytes: %v", written, copyErr)
		return fr
	}
	if closeErr != nil {
		fr.Status = "failed"
		fr.Error = fmt.Sprintf("close file: %v", closeErr)
		return fr
	}

	status := "downloaded"
	if item.Size > 0 && written != item.Size {
		rebuiltOnTheFly := item.IsWiki && sr.ContentLength < 0 && sr.Chunked &&
			(isImageMIME(item.MIMEType) || isImageMIME(sr.ContentType) || isImageMIME(DetectMIME(item.Filename)))
		if !rebuiltOnTheFly {
			fr.Status = "failed"
			fr.Error = fmt.Sprintf("received %d bytes, expected %d", written, item.Size)
			return fr
		}
		status = "rebuilt"
	}

	if err := os.Rename(partialPath, dest); err != nil {
		fr.Status = "failed"
		fr.Error = fmt.Sprintf("move partial file into place: %v", err)
		return fr
	}
	removePartial = false
	fr.Size = written
	fr.Status = status
	return fr
}

func compareItemID(a, b string) int {
	if ai, aok := parseDecimalID(a); aok {
		if bi, bok := parseDecimalID(b); bok {
			if ai < bi {
				return -1
			}
			if ai > bi {
				return 1
			}
		}
	}
	return strings.Compare(a, b)
}

func parseDecimalID(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func isImageMIME(ct string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "image/")
}

func isUnexpectedHTML(respCT, itemMIME string) bool {
	ct := strings.ToLower(strings.TrimSpace(respCT))
	if !strings.HasPrefix(ct, "text/html") && !strings.HasPrefix(ct, "application/xhtml+xml") {
		return false
	}
	m := strings.ToLower(strings.TrimSpace(itemMIME))
	return !strings.HasPrefix(m, "text/html") && !strings.Contains(m, "xhtml")
}

// DetectMIME determines an attachment Content-Type from filename extension, defaulting to application/octet-stream.
func DetectMIME(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			if semi := strings.IndexByte(ct, ';'); semi >= 0 {
				ct = strings.TrimSpace(ct[:semi])
			}
			return ct
		}
		switch ext {
		case ".log", ".md", ".yaml", ".yml", ".toml":
			return "text/plain"
		case ".json":
			return "application/json"
		}
	}
	return "application/octet-stream"
}
