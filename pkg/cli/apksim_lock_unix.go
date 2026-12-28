//go:build !windows

package cli

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// lockInstance takes an exclusive, non-blocking flock on path and holds it
// until release is called. The kernel drops the lock when the file is closed or
// the process dies, so a crashed runner never leaves the instance claimed.
// errInstanceLocked means another process holds it.
func lockInstance(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("apksim: instance lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errInstanceLocked
		}
		return nil, fmt.Errorf("apksim: instance lock: %w", err)
	}
	return func() { _ = f.Close() }, nil
}
