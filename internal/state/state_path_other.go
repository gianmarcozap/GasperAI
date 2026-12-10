//go:build !windows

package state

import "path/filepath"

func resolveExistingLocation(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
