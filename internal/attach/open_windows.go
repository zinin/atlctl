//go:build windows

package attach

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

func openPartialFile(path string) (*os.File, error) {
	fi, err := os.Lstat(path)
	if err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("partial path is a symlink: %s", path)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("partial path is not a regular file: %s", path)
		}
		if rerr := os.Remove(path); rerr != nil {
			return nil, fmt.Errorf("remove stale partial file %s: %w", path, rerr)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("stat partial file %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create partial file %s: %w", path, err)
	}
	return f, nil
}
