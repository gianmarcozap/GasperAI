package pr

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCheckDiffBudgetAndWarning(t *testing.T) {
	orig := RunCommand
	t.Cleanup(func() { RunCommand = orig })

	RunCommand = func(_, name string, args ...string) (string, error) {
		if name == "git" && len(args) >= 2 && args[0] == "diff" {
			return "400\t250\tbig.go\n10\t5\tsmall.go\n", nil
		}
		return "", nil
	}

	budget, err := CheckDiffBudget(".", "main", 15, 600)
	if err != nil {
		t.Fatalf("CheckDiffBudget failed: %v", err)
	}
	if !budget.Exceeded || budget.FilesChanged != 2 || budget.Insertions != 410 || budget.Deletions != 255 {
		t.Fatalf("expected budget exceeded, got %+v", budget)
	}
	if !strings.Contains(budget.Recommendation, "gasperai lens") {
		t.Fatalf("missing planner recommendation: %+v", budget)
	}
}

func TestBuildBodyAndCreatePR(t *testing.T) {
	orig := RunCommand
	t.Cleanup(func() { RunCommand = orig })

	var calls [][]string
	RunCommand = func(_, name string, args ...string) (string, error) {
		calls = append(calls, append([]string{name}, args...))
		if name == "gh" && len(args) > 0 && args[0] == "pr" && args[1] == "create" {
			return "https://github.com/example/repo/pull/42\n", nil
		}
		return "", nil
	}

	ev := EvidenceSummary{
		TaskID:        "auth-jwt",
		Objective:     "Rotate refresh tokens on every use",
		Branch:        "gasper/auth-jwt",
		BaseBranch:    "main",
		Criteria:      []string{"Expired token returns 401"},
		Checks:        []CheckSummary{{Command: "go test ./...", ExitCode: 0, Protection: "windows_read_lock"}},
		ReviewOutcome: "approved",
		DiffBudget:    &DiffBudget{FilesChanged: 3, Insertions: 80, Deletions: 12},
	}

	body := BuildBody(ev)
	for _, want := range []string{"Rotate refresh tokens", "Expired token returns 401", "go test ./...", "windows_read_lock", "**approved**"} {
		if !strings.Contains(body, want) {
			t.Fatalf("PR body missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Co-Authored-By") {
		t.Fatalf("PR body must not include Co-Authored-By:\n%s", body)
	}

	res, err := Create(".", ev, true)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if res.URL != "https://github.com/example/repo/pull/42" || !res.Draft {
		t.Fatalf("unexpected CreateResult: %+v", res)
	}
	if len(calls) != 2 || !slices.Equal(calls[0], []string{"git", "push", "-u", "origin", "gasper/auth-jwt"}) {
		t.Fatalf("unexpected command calls: %+v", calls)
	}

	// Refuses main branch directly.
	ev.Branch = "main"
	if _, err := Create(".", ev, false); err == nil || !strings.Contains(err.Error(), "non-default") {
		t.Fatalf("expected main-branch refusal, got %v", err)
	}
}

func TestPRStatusParsing(t *testing.T) {
	orig := RunCommand
	t.Cleanup(func() { RunCommand = orig })

	RunCommand = func(_, name string, args ...string) (string, error) {
		return `{"url":"https://github.com/example/repo/pull/42","state":"OPEN","statusCheckRollup":[{"name":"Verify (ubuntu-latest)","status":"COMPLETED","conclusion":"SUCCESS"},{"name":"Verify (windows-latest)","status":"COMPLETED","conclusion":"FAILURE"},{"name":"Lint","status":"IN_PROGRESS","conclusion":""}]}`, nil
	}

	res, err := Status(".", "gasper/auth-jwt", false)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if res.Passed != 1 || res.Failed != 1 || res.Pending != 1 || len(res.Checks) != 3 {
		t.Fatalf("unexpected StatusResult: %+v", res)
	}
}

func TestCreateLeavesDraftWhenTheOpenedHeadDiffers(t *testing.T) {
	original := RunCommand
	t.Cleanup(func() { RunCommand = original })
	const url = "https://example.invalid/pull/42"
	const verified = "verified-sha"
	RunCommand = func(_ string, name string, args ...string) (string, error) {
		switch {
		case name == "git" && args[0] == "push":
			if !slices.Contains(args, verified+":refs/heads/feature") {
				t.Fatalf("push was not pinned: %v", args)
			}
		case name == "git" && args[0] == "branch":
		case name == "gh" && args[1] == "create":
			if args[len(args)-1] != "--draft" || strings.Contains(args[len(args)-2], "Verification Evidence") {
				t.Fatalf("unconfirmed PR must start as a draft without passing evidence: %v", args)
			}
			return url, nil
		case name == "gh" && args[1] == "view":
			return `{"headRefOid":"a-different-commit"}`, nil
		default:
			t.Fatalf("unexpected command for an unverified PR head: %s %v", name, args)
		}
		return "", nil
	}
	result, err := Create(t.TempDir(), EvidenceSummary{
		TaskID: "sample", Branch: "feature", BaseBranch: "main", Commit: verified, Verified: true,
		Checks: []CheckSummary{{Command: "go test ./..."}},
	}, false)
	if err == nil || !strings.Contains(err.Error(), "a-different-commit") || !result.Draft || result.URL != url {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestCreateRestoresDraftWhenRefsMoveDuringPromotion(t *testing.T) {
	const url = "https://example.invalid/pull/42"
	const verified = "verified-sha"
	const base = "expected-base"
	for _, tc := range []struct {
		name, moved, expected   string
		undoFails, lostResponse bool
	}{
		{"head", `{"headRefOid":"moved-head","baseRefOid":"expected-base"}`, "head is moved-head", false, false},
		{"base", `{"headRefOid":"verified-sha","baseRefOid":"rewound-base"}`, "base is rewound-base", false, false},
		{"undo", `{"headRefOid":"verified-sha","baseRefOid":"rewound-base"}`, "closed PR", true, false},
		{"evidence", `{"headRefOid":"verified-sha","baseRefOid":"expected-base"}`, "required evidence failed", false, false},
		{"lost-ready-response", `{"headRefOid":"moved-head","baseRefOid":"expected-base"}`, "head is moved-head", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := RunCommand
			t.Cleanup(func() { RunCommand = original })
			promoted, reverted, resetBody, closed := false, false, false, false
			RunCommand = func(_ string, name string, args ...string) (string, error) {
				if name == "git" {
					return "", nil
				}
				switch args[1] {
				case "create":
					return url, nil
				case "view":
					if promoted {
						return strings.TrimSuffix(tc.moved, "}") + `,"isDraft":false}`, nil
					}
					return `{"headRefOid":"verified-sha","baseRefOid":"expected-base","isDraft":true}`, nil
				case "ready":
					if slices.Contains(args, "--undo") {
						if tc.undoFails {
							return "", errors.New("cannot convert to draft")
						}
						reverted = true
					} else {
						promoted = true
						if tc.lostResponse {
							return "", errors.New("connection closed after promotion")
						}
					}
				case "edit":
					if promoted {
						resetBody = !strings.Contains(args[len(args)-1], "Verification Evidence")
					}
				case "close":
					closed = true
				default:
					t.Fatalf("unexpected command: %s %v", name, args)
				}
				return "", nil
			}
			result, err := Create(t.TempDir(), EvidenceSummary{
				TaskID: "sample", Branch: "feature", BaseBranch: "main", Commit: verified,
				BaseCommit: base, Verified: true, Checks: []CheckSummary{{Command: "go test ./..."}},
				Authorize: func() error {
					if tc.name == "evidence" && promoted {
						return errors.New("required evidence failed")
					}
					return nil
				},
			}, false)
			if err == nil || !strings.Contains(err.Error(), tc.expected) || result.Draft == tc.undoFails ||
				!promoted || !resetBody || reverted == tc.undoFails || closed != tc.undoFails {
				t.Fatalf("result=%+v err=%v promoted=%v reverted=%v reset=%v closed=%v", result, err, promoted, reverted, resetBody, closed)
			}
		})
	}
}
