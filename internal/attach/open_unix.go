//go:build !windows

package attach

import (
	"fmt"
	"os"
	"syscall"
)

func openPartialFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create partial file %s: %w", path, err)
	}
	return f, nil
}
