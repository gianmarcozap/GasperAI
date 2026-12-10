package workflow

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/gianmarcozap/GasperAI/internal/pr"
)

func TestPRUsesRemoteBaseWhenLocalBaseIsAhead(t *testing.T) {
	root := initWorkflowGitRepo(t)
	origin := t.TempDir()
	gitTaskFixture(t, root, "init", "--bare", origin)
	gitTaskFixture(t, root, "remote", "add", "origin", origin)
	gitTaskFixture(t, root, "push", "origin", "main")

	gitTaskFixture(t, root, "switch", "-c", "feature")
	if err := os.Mkdir(filepath.Join(root, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	migration := "migrations/001.sql"
	write(t, root, migration, "CREATE TABLE fixture (id int);\n")
	gitTaskFixture(t, root, "add", migration)
	gitTaskFixture(t, root, "commit", "-m", "add fixture migration")
	gitTaskFixture(t, root, "branch", "-f", "main", "HEAD")

	const id = "remote-base"
	invoke(t, root, 0, "start", id, "-", "Add fixture migration", "Verify")
	invoke(t, root, 0, "prepare", id, "--accept", "Fixture passes", "--script", "go", "test")
	invoke(t, root, 0, "verify", id, "--locked", "go.mod#go.test", "fixture.go")
	approveFixture(t, root, id, "standard", migration)
	if code, err := RunGate(root, "backend", []string{"check", id, "--only", "sec"}, io.Discard); code != 0 || err != nil {
		t.Fatalf("local sec gate exit=%d error=%v", code, err)
	}
	read := func() (deliveryReport, *deliveryReport) {
		t.Helper()
		var report struct {
			Delivery   deliveryReport  `json:"delivery"`
			PRDelivery *deliveryReport `json:"pr_delivery"`
		}
		if err := json.Unmarshal(invoke(t, root, 0, "resume", id), &report); err != nil {
			t.Fatal(err)
		}
		return report.Delivery, report.PRDelivery
	}
	local, remote := read()
	if local.Status != "ready" || remote == nil || remote.Status != "blocked" || !hasDeliveryNext(*remote, "backend:db", "missing", "gasperai backend check") {
		t.Fatalf("resume did not distinguish local merge and PR readiness: local=%+v remote=%+v", local, remote)
	}
	gitTaskFixture(t, root, "update-ref", "-d", "refs/remotes/origin/main")

	original := pr.RunCommand
	t.Cleanup(func() { pr.RunCommand = original })
	pr.RunCommand = func(dir, name string, args ...string) (string, error) {
		if name == "gh" || name == "git" && len(args) > 0 && args[0] == "push" {
			t.Fatalf("tried to deliver a migration without evidence for the remote base: %s %v", name, args)
		}
		return original(dir, name, args...)
	}
	assertDeliveryRefused(t, root, "backend:db missing", "pr", id, "create")
	_, remote = read()
	if remote == nil || remote.TargetBranch != "main" || !hasDeliveryNext(*remote, "backend:db", "missing", "gasperai backend check") {
		t.Fatalf("resume lost the remote base from the failed PR attempt: %+v", remote)
	}

	// Refresh the tracking ref after origin advances to the reviewed commit.
	gitTaskFixture(t, root, "push", "origin", "HEAD:refs/heads/main")
	gitTaskFixture(t, root, "fetch", "origin", "main")
	if _, remote = read(); remote != nil {
		t.Fatalf("resume ignored the refreshed tracking ref: %+v", remote)
	}
}
