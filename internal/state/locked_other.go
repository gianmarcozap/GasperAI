//go:build !windows

package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

// LockInputs acquires POSIX shared read locks (flock LOCK_SH) on all declared
// workspace-local input files on Linux and macOS.
func LockInputs(root string, names []string) (func(), error) {
	if len(names) == 0 {
		return nil, errors.New("locked check requires at least one input")
	}
	workspace, err := CanonicalLocation(root)
	if err != nil {
		return nil, err
	}
	unique := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !filepath.IsLocal(name) {
			return nil, fmt.Errorf("input must be a relative workspace file: %q", name)
		}
		path := filepath.Join(workspace, name)
		if err := RequireUnredirected(path); err != nil {
			return nil, fmt.Errorf("input %q: %w", name, err)
		}
		canonical, err := CanonicalLocation(path)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(workspace, canonical)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("input is outside the workspace: %q", name)
		}
		if !seen[canonical] {
			seen[canonical] = true
			unique = append(unique, canonical)
		}
	}
	slices.Sort(unique)

	files := make([]*os.File, 0, len(unique))
	release := func() {
		for _, f := range files {
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			_ = f.Close()
		}
	}
	for _, path := range unique {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			release()
			return nil, fmt.Errorf("locked input must be a regular file: %q", path)
		}
		f, err := os.Open(path)
		if err != nil {
			release()
			return nil, fmt.Errorf("open locked input %q: %w", path, err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
			_ = f.Close()
			release()
			return nil, fmt.Errorf("lock input %q: %w", path, err)
		}
		files = append(files, f)
	}
	return release, nil
}
