package state

import (
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
)

// Pin regular files against ordinary Windows writes/deletes and their workspace
// directories against rename. This is not a sandbox for untrusted commands.
func LockInputs(root string, names []string) (func(), error) {
	var handles []syscall.Handle
	release := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			syscall.CloseHandle(handles[i])
		}
	}
	seen := map[string]bool{}
	var pin func(string, bool) error
	pin = func(path string, directory bool) error {
		if path != root {
			if err := pin(filepath.Dir(path), true); err != nil {
				return err
			}
		}
		if seen[path] {
			return nil
		}
		name, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		share := uint32(syscall.FILE_SHARE_READ)
		access := uint32(syscall.GENERIC_READ)
		if directory {
			share |= syscall.FILE_SHARE_WRITE
			access = 0
		}
		h, err := syscall.CreateFile(name, access, share, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return fmt.Errorf("lock %q: %w", path, err)
		}
		handles = append(handles, h)
		var info syscall.ByHandleFileInformation
		if err = syscall.GetFileInformationByHandle(h, &info); err != nil {
			return err
		}
		if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
			return fmt.Errorf("unsupported locked input path: %q", path)
		}
		seen[path] = true
		return nil
	}
	root = filepath.Clean(root)
	for _, n := range names {
		if !filepath.IsLocal(n) || filepath.Clean(n) == "." {
			release()
			return nil, errors.New("locked inputs must be relative workspace files")
		}
		if err := pin(filepath.Join(root, n), false); err != nil {
			release()
			return nil, err
		}
	}
	return release, nil
}
