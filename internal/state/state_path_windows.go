package state

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var getFinalPathName = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")

func resolveExistingLocation(path string) (string, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	handle, err := syscall.CreateFile(name, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(handle)

	// Unlike filepath.EvalSymlinks on this runtime, opening the target
	// follows Windows directory junctions before returning its final path.
	for size := 512; size <= 32768; {
		buf := make([]uint16, size)
		n, _, callErr := getFinalPathName.Call(uintptr(handle), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
		if n == 0 {
			return "", fmt.Errorf("resolve final Windows path: %w", callErr)
		}
		if n >= uintptr(len(buf)) {
			if n >= 32768 {
				break
			}
			size = int(n) + 1
			continue
		}
		final := syscall.UTF16ToString(buf[:n])
		switch {
		case strings.HasPrefix(final, `\\?\UNC\`):
			final = `\\` + strings.TrimPrefix(final, `\\?\UNC\`)
		case strings.HasPrefix(final, `\\?\`):
			final = strings.TrimPrefix(final, `\\?\`)
		default:
			return "", errors.New("unexpected final Windows path namespace")
		}
		if !filepath.IsAbs(final) {
			return "", errors.New("final Windows path is not absolute")
		}
		return filepath.Clean(final), nil
	}
	return "", errors.New("final Windows path exceeds the supported length")
}
