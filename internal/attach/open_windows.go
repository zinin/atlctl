//go:build windows

package attach

import (
	"fmt"
	"os"
)

func openPartialFile(path string) (*os.File, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("partial path is a symlink: %s", path)
		}
		return nil, fmt.Errorf("partial file already exists: %s", path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create partial file %s: %w", path, err)
	}
	return f, nil
}
