package worktree

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// CommitFile identifies a tracked regular blob inside an immutable Git commit.
type CommitFile struct {
	Path string
	Blob string
	Size int64
}

func gitOutput(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", gitArgsWithPlatformDefaults(args...)...)
	cmd.Dir = root
	out, err := cmd.Output()
	if failure, ok := err.(*exec.ExitError); ok {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(failure.Stderr)))
	}
	return out, err
}

// MainRoot returns the primary checkout of a linked worktree.
func MainRoot(root string) (string, error) {
	mainRoot, _, err := WorktreePaths(root)
	return mainRoot, err
}

// WorktreePaths returns the primary checkout path and any linked worktree paths
// for the Git repository containing root.
func WorktreePaths(root string) (string, []string, error) {
	out, err := gitOutput(root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", nil, err
	}
	var mainRoot string
	var linked []string
	for entry := range bytes.SplitSeq(out, []byte{0}) {
		path, ok := strings.CutPrefix(string(entry), "worktree ")
		if !ok || path == "" {
			continue
		}
		if mainRoot == "" {
			mainRoot = path
		} else {
			linked = append(linked, path)
		}
	}
	if mainRoot == "" {
		return "", nil, fmt.Errorf("Git did not identify the primary checkout")
	}
	return mainRoot, linked, nil
}

// Commit resolves a ref to an immutable commit.
func Commit(root, ref string) (string, error) {
	out, err := gitOutput(root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	return strings.TrimSpace(string(out)), err
}

// HasRegularFile reports whether path is a tracked regular file in commit.
func HasRegularFile(root, commit, path string) (bool, error) {
	clean, ok := cleanCommitPath(path)
	if !ok || clean == "." {
		return false, nil
	}
	out, err := gitOutput(root, "ls-tree", "-z", commit, "--", clean)
	if err != nil {
		return false, err
	}
	mode, kind, _, _, entryPath, parsed := parseTreeEntry(bytes.TrimSuffix(out, []byte{0}))
	return parsed && isRegularBlob(mode, kind) && entryPath == clean, nil
}

// HasCommitDir reports whether dir is a tracked tree directory in commit.
func HasCommitDir(root, commit, dir string) (bool, error) {
	clean, ok := cleanCommitPath(dir)
	if !ok {
		return false, nil
	}
	if clean == "." {
		return true, nil
	}
	out, err := gitOutput(root, "ls-tree", "-z", commit, "--", clean)
	if err != nil {
		return false, err
	}
	mode, kind, _, _, entryPath, parsed := parseTreeEntry(bytes.TrimSuffix(out, []byte{0}))
	return parsed && mode == "040000" && kind == "tree" && entryPath == clean, nil
}

// ListCommitFiles returns all tracked regular files under dir in commit.
func ListCommitFiles(root, commit, dir string) ([]CommitFile, error) {
	clean, ok := cleanCommitPath(dir)
	if !ok {
		return nil, nil
	}
	args := []string{"ls-tree", "-r", "-l", "-z", commit}
	prefix := ""
	if clean != "." {
		args = append(args, "--", clean)
		prefix = clean + "/"
	}
	out, err := gitOutput(root, args...)
	if err != nil {
		return nil, err
	}
	var files []CommitFile
	for raw := range bytes.SplitSeq(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		mode, kind, oid, size, entryPath, parsed := parseTreeEntry(raw)
		if !parsed || !isRegularBlob(mode, kind) {
			continue
		}
		if prefix != "" && !strings.HasPrefix(entryPath, prefix) {
			continue
		}
		files = append(files, CommitFile{Path: entryPath, Blob: oid, Size: size})
	}
	return files, nil
}

// ReadCommitBlob reads the exact contents of a Git blob object.
func ReadCommitBlob(root, oid string) ([]byte, error) {
	return gitOutput(root, "cat-file", "blob", oid)
}

// ForEachCommitBlob streams the exact contents of each blob in files using a
// single `git cat-file --batch` process.
func ForEachCommitBlob(root string, files []CommitFile, fn func(CommitFile, []byte) error) error {
	if len(files) == 0 {
		return nil
	}
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}

	writeErrCh := make(chan error, 1)
	go func() {
		bw := bufio.NewWriter(stdin)
		var writeErr error
		for _, f := range files {
			if _, err := bw.WriteString(f.Blob); err != nil {
				writeErr = err
				break
			}
			if err := bw.WriteByte('\n'); err != nil {
				writeErr = err
				break
			}
		}
		if writeErr == nil {
			writeErr = bw.Flush()
		}
		if closeErr := stdin.Close(); writeErr == nil {
			writeErr = closeErr
		}
		writeErrCh <- writeErr
	}()

	reader := bufio.NewReader(stdout)
	var readErr error
	for _, f := range files {
		headerLine, err := reader.ReadString('\n')
		if err != nil {
			readErr = fmt.Errorf("git cat-file --batch header for %s: %w", f.Path, err)
			break
		}
		header := strings.TrimRight(headerLine, "\r\n")
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[0] != f.Blob || fields[1] != "blob" {
			readErr = fmt.Errorf("git cat-file --batch: unexpected response %q for %s", header, f.Path)
			break
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			readErr = fmt.Errorf("git cat-file --batch: invalid size %q for %s", fields[2], f.Path)
			break
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(reader, body); err != nil {
			readErr = fmt.Errorf("git cat-file --batch body for %s: %w", f.Path, err)
			break
		}
		delim, err := reader.ReadByte()
		if err != nil || delim != '\n' {
			readErr = fmt.Errorf("git cat-file --batch delimiter for %s: %v", f.Path, err)
			break
		}
		if err := fn(f, body); err != nil {
			readErr = err
			break
		}
	}

	if readErr != nil {
		_ = stdout.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-writeErrCh
		_ = cmd.Wait()
		return readErr
	}

	writeErr := <-writeErrCh
	waitErr := cmd.Wait()
	if waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("git cat-file --batch: %w: %s", waitErr, msg)
		}
		return fmt.Errorf("git cat-file --batch: %w", waitErr)
	}
	if writeErr != nil {
		return fmt.Errorf("git cat-file --batch stdin: %w", writeErr)
	}
	return nil
}

// ReadCommitFile reads a tracked regular file directly from commit.
// It returns os.ErrNotExist only when the path is absent from commit.
func ReadCommitFile(root, commit, path string) ([]byte, error) {
	clean, ok := cleanCommitPath(path)
	if !ok || clean == "." {
		return nil, fmt.Errorf("invalid repository file path %q", path)
	}
	out, err := gitOutput(root, "ls-tree", "-z", commit, "--", clean)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSuffix(out, []byte{0})
	if len(trimmed) == 0 {
		return nil, os.ErrNotExist
	}
	mode, kind, oid, _, entryPath, parsed := parseTreeEntry(trimmed)
	if !parsed || !isRegularBlob(mode, kind) || entryPath != clean {
		return nil, fmt.Errorf("%q in commit %s is not a regular file", clean, commit)
	}
	return ReadCommitBlob(root, oid)
}

func cleanCommitPath(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" {
		return ".", true
	}
	cleaned := filepath.Clean(filepath.FromSlash(p))
	slashed := filepath.ToSlash(cleaned)
	if slashed == "." {
		return ".", true
	}
	if !filepath.IsLocal(cleaned) || strings.HasPrefix(slashed, "/") {
		return "", false
	}
	return slashed, true
}

func isRegularBlob(mode, kind string) bool {
	return kind == "blob" && (mode == "100644" || mode == "100755")
}

func parseTreeEntry(raw []byte) (mode, kind, oid string, size int64, path string, ok bool) {
	meta, pathBytes, found := bytes.Cut(raw, []byte{'\t'})
	if !found || len(pathBytes) == 0 {
		return "", "", "", -1, "", false
	}
	fields := strings.Fields(string(meta))
	if len(fields) == 3 {
		return fields[0], fields[1], fields[2], -1, string(pathBytes), true
	}
	if len(fields) == 4 {
		parsedSize := int64(-1)
		if fields[3] != "-" {
			v, err := strconv.ParseInt(fields[3], 10, 64)
			if err != nil {
				return "", "", "", -1, "", false
			}
			parsedSize = v
		}
		return fields[0], fields[1], fields[2], parsedSize, string(pathBytes), true
	}
	return "", "", "", -1, "", false
}

// CleanCommit identifies a deliverable checkout. A dirty/non-Git checkout can
// still run checks, but those receipts cannot prove a delivered commit.
func CleanCommit(root string) (string, error) {
	if !IsGitRepo(root) {
		return "", nil
	}
	commit, err := Commit(root, "HEAD")
	if err != nil {
		return "", nil // An initial checkout can run checks before it has a commit.
	}
	status, err := gitOutput(root, "status", "--porcelain", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil || len(status) != 0 {
		return "", err
	}
	after, err := Commit(root, "HEAD")
	if err != nil {
		return "", err
	}
	if commit != after {
		return "", fmt.Errorf("checkout HEAD changed during inspection")
	}
	return commit, nil
}

// DefaultBase looks for the remote default branch, then the common local defaults.
func DefaultBase(root string) string {
	if out, err := gitOutput(root, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		remote := strings.TrimSpace(string(out))
		local := strings.TrimPrefix(remote, "origin/")
		if _, err := Commit(root, local); err == nil {
			return local
		}
		return remote
	}
	for _, ref := range []string{"main", "master"} {
		if _, err := Commit(root, ref); err == nil {
			return ref
		}
	}
	return "HEAD"
}

// MergeBase pins the comparison to a commit before running any gate.
func MergeBase(root, head, base string) (string, error) {
	if base == "" {
		if !IsGitRepo(root) {
			return "", nil
		}
		if _, err := Commit(root, "HEAD"); err != nil {
			return "", nil
		}
		base = DefaultBase(root)
	}
	ref, err := Commit(root, base)
	if err != nil {
		return "", fmt.Errorf("resolve comparison base %q: %w", base, err)
	}
	out, err := gitOutput(root, "merge-base", head, ref)
	return strings.TrimSpace(string(out)), err
}

// ChangedFilesBetween lists files changed between two immutable commits.
func ChangedFilesBetween(root, baseCommit, commit string) (map[string]bool, error) {
	if baseCommit == "" {
		return nil, fmt.Errorf("--changed-only requires a Git checkout with a comparison base")
	}
	out, err := gitOutput(root, "diff", "--name-only", "-z", "--no-renames", baseCommit, commit, "--")
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	for path := range bytes.SplitSeq(out, []byte{0}) {
		if len(path) > 0 {
			files[string(path)] = true
		}
	}
	return files, nil
}

// ChangedFiles includes commits, staged and unstaged edits, and untracked
// non-ignored files. NUL-delimited paths preserve spaces and rename endpoints.
func ChangedFiles(root, baseCommit string) (map[string]bool, error) {
	if baseCommit == "" {
		return nil, fmt.Errorf("--changed-only requires a Git checkout with a comparison base")
	}
	diff, err := gitOutput(root, "diff", "--name-only", "-z", "--no-renames", baseCommit, "--")
	if err != nil {
		return nil, err
	}
	staged, err := gitOutput(root, "diff", "--cached", "--name-only", "-z", "--no-renames", baseCommit, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := gitOutput(root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	for _, output := range [][]byte{diff, staged, untracked} {
		for path := range bytes.SplitSeq(output, []byte{0}) {
			if len(path) > 0 {
				files[string(path)] = true
			}
		}
	}
	return files, nil
}
