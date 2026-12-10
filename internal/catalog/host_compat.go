package catalog

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

const (
	HostClaude = "claude"

	MinAntigravityVersion = "1.5.14"
	MinCodexVersion       = "0.170.0"
	MinClaudeVersion      = "1.0.0"
)

var (
	AntigravityRequiredFlags = []string{
		"--model",
		"--sandbox",
		"--disable-slash-commands",
		"--input-format",
		"--output-format",
		"--print-timeout",
	}
	CodexRequiredExecFlags = []string{
		"--model",
		"--sandbox",
		"--json",
		"--ignore-user-config",
		"--ignore-rules",
		"--ephemeral",
	}
	ClaudeRequiredFlags = []string{
		"--print",
		"--output-format",
		"--model",
		"--permission-mode",
		"--tools",
		"--no-session-persistence",
		"--disable-slash-commands",
	}
)

type SemVer struct {
	Major int
	Minor int
	Patch int
}

var (
	semverPattern       = regexp.MustCompile(`(?i)\bv?(\d+)\.(\d+)\.(\d+)\b`)
	strictSemverPattern = regexp.MustCompile(`^(?i)v?(\d+)\.(\d+)\.(\d+)$`)
)

func (v SemVer) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

func (v SemVer) AtLeast(min SemVer) bool {
	if v.Major != min.Major {
		return v.Major > min.Major
	}
	if v.Minor != min.Minor {
		return v.Minor > min.Minor
	}
	return v.Patch >= min.Patch
}

func parseSemverParts(match []string) (SemVer, bool) {
	if len(match) != 4 {
		return SemVer{}, false
	}
	major, err1 := strconv.Atoi(match[1])
	minor, err2 := strconv.Atoi(match[2])
	patch, err3 := strconv.Atoi(match[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return SemVer{}, false
	}
	return SemVer{Major: major, Minor: minor, Patch: patch}, true
}

func ParseSemVer(s string) (SemVer, bool) {
	return parseSemverParts(strictSemverPattern.FindStringSubmatch(strings.TrimSpace(s)))
}

func ExtractSemVer(s string) (SemVer, bool) {
	return parseSemverParts(semverPattern.FindStringSubmatch(s))
}

func SemVerAtLeast(version, minimum string) (SemVer, bool) {
	min, ok := ParseSemVer(minimum)
	if !ok {
		return SemVer{}, false
	}
	v, ok := ExtractSemVer(version)
	if !ok {
		return SemVer{}, false
	}
	return v, v.AtLeast(min)
}

func isFlagStartBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', ',', '[', '(', '|', '\'', '"', '`':
		return true
	default:
		return false
	}
}

func isFlagEndBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', ',', '=', '<', '[', ']', ')', '|', ':', '.', '\'', '"', '`':
		return true
	default:
		return false
	}
}

func ContainsCapabilityFlag(helpText, flag string) bool {
	if flag == "" {
		return false
	}
	offset := 0
	for offset <= len(helpText)-len(flag) {
		idx := strings.Index(helpText[offset:], flag)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(flag)
		startOK := start == 0 || isFlagStartBoundary(helpText[start-1])
		endOK := end == len(helpText) || isFlagEndBoundary(helpText[end])
		if startOK && endOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func MissingCapabilityFlags(helpText string, required []string) []string {
	var missing []string
	for _, flag := range required {
		if !ContainsCapabilityFlag(helpText, flag) {
			missing = append(missing, flag)
		}
	}
	return missing
}

type HostCommandRunner func(ctx context.Context, dir, executable string, args ...string) (string, error)

var RunHostCommand HostCommandRunner = DefaultRunHostCommand

func DefaultRunHostCommand(ctx context.Context, dir, executable string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}
