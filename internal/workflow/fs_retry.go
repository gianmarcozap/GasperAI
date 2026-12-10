package workflow

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var (
	renameFileFn            = os.Rename
	renameRetrySleep        = time.Sleep
	renameRetryBackoffs     = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond, 120 * time.Millisecond, 160 * time.Millisecond}
	forceRenameRetryForTest = false
)

// isTransientWindowsRenameErr reports whether err is a transient Windows file
// lock / sharing violation (e.g., Defender or concurrent reader holding the path).
func isTransientWindowsRenameErr(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case 5, 32, 33: // ERROR_ACCESS_DENIED, ERROR_SHARING_VIOLATION, ERROR_LOCK_VIOLATION
			return true
		}
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, needle := range []string{
		"sharing violation",
		"used by another process",
		"access is denied",
		"cannot access the file",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

// renameWithRetry atomically renames src to dst, retrying briefly on Windows
// when another process (such as antivirus or a live dashboard poll) momentarily
// holds a handle to dst.
func renameWithRetry(src, dst string) error {
	err := renameFileFn(src, dst)
	if err == nil {
		return nil
	}
	if runtime.GOOS != "windows" && !forceRenameRetryForTest {
		return err
	}
	for _, delay := range renameRetryBackoffs {
		if !isTransientWindowsRenameErr(err) {
			return err
		}
		renameRetrySleep(delay)
		err = renameFileFn(src, dst)
		if err == nil {
			return nil
		}
	}
	return err
}
