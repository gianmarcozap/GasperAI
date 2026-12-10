package version

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func BinaryName() string {
	if runtime.GOOS == "windows" {
		return "gasperai.exe"
	}
	return "gasperai"
}

// LookupExecutable returns the command search result, including relative matches
// rejected by os/exec, so callers can diagnose shadowing without running a binary.
func LookupExecutable() (string, error) {
	name, err := exec.LookPath("gasperai")
	if name == "" {
		return "", err
	}
	absolute, pathErr := filepath.Abs(name)
	return absolute, errors.Join(err, pathErr)
}

// MatchesExecutable reports whether launching path would use the installation
// at target. Two hardlinks to the same file can diverge after reinstalling it.
func MatchesExecutable(path, target string) bool {
	if sameExecutableLocation(path, target) {
		return true
	}
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && sameExecutableLocation(resolved, target)
}

func sameExecutableLocation(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	left, right = cleanExecutablePath(left), cleanExecutablePath(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func cleanExecutablePath(path string) string {
	dir, file := filepath.Split(path)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(resolved, file)
	}
	return filepath.Clean(path)
}
