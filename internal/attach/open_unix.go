//go:build !windows

package attach

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

func openPartialFile(path string) (*os.File, error) {
	const flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL | syscall.O_NOFOLLOW
	f, err := os.OpenFile(path, flags, 0o600)
	if err == nil {
		return f, nil
	}
	if errors.Is(err, fs.ErrExist) {
		fi, lerr := os.Lstat(path)
		if lerr != nil {
			return nil, fmt.Errorf("create partial file %s: %w", path, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("partial path is a symlink: %s", path)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("partial path is not a regular file: %s", path)
		}
		if rerr := os.Remove(path); rerr != nil {
			return nil, fmt.Errorf("remove stale partial file %s: %w", path, rerr)
		}
		f, err = os.OpenFile(path, flags, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create partial file %s: %w", path, err)
		}
		return f, nil
	}
	return nil, fmt.Errorf("create partial file %s: %w", path, err)
}
