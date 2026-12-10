package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gianmarcozap/GasperAI/internal/lenses"
)

type lensReceipt struct {
	TaskID   string          `json:"task_id"`
	Lens     string          `json:"lens"`
	Role     string          `json:"role"`
	Model    string          `json:"model,omitempty"`
	Mode     string          `json:"mode"`
	Prompt   string          `json:"prompt,omitempty"`
	Output   json.RawMessage `json:"output,omitempty"`
	Verified bool            `json:"verified"`
}

func runLens(root, dir string, args []string, out io.Writer) error {
	if len(args) < 1 || len(args) > 2 || !lenses.ValidKind(args[0]) {
		return errors.New("lens requires analyst|architect|planner|qa [--live|--use-antigravity|--use-codex|--use-claude]")
	}
	kind := args[0]
	liveFlag := ""
	if len(args) == 2 {
		if _, ok := parseLiveHostFlag(args[1]); !ok {
			return errors.New("lens accepts only optional --live, --use-antigravity, --use-codex (--use-chatgpt), or --use-claude")
		}
		liveFlag = args[1]
	}

	var task taskRecord
	if err := readJSON(filepath.Join(dir, "task.json"), &task); err != nil {
		return err
	}

	var briefText, guideText, sharedMem string
	if raw, err := os.ReadFile(filepath.Join(root, projectBriefName)); err == nil {
		briefText = string(raw)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "gasper", "changes", task.ID+".md")); err == nil {
		guideText = string(raw)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "GASPER_MEMORY.md")); err == nil {
		sharedMem = string(raw)
	}
	var criteria []string
	if guide, err := readGuide(root, task.ID); err == nil && guide != nil {
		criteria = guide.Preparation.Criteria
	}

	prompt, err := lenses.BuildPrompt(kind, lenses.Context{
		TaskID:       task.ID,
		Objective:    task.Objective,
		ProjectBrief: briefText,
		ChangeGuide:  guideText,
		SharedMemory: sharedMem,
		Criteria:     criteria,
	})
	if err != nil {
		return err
	}

	roleName := "orchestrator"
	if kind == lenses.KindQA {
		roleName = "reviewer"
	}

	if liveFlag == "" {
		return encodeJSON(out, lensReceipt{
			TaskID:   task.ID,
			Lens:     kind,
			Role:     roleName,
			Mode:     "preview",
			Prompt:   prompt,
			Verified: false,
		})
	}

	if err := validateLiveHostFlag(liveFlag, task.Profile.Host); err != nil {
		return err
	}
	r := task.Profile.Roles[roleName]
	if strings.TrimSpace(r.Model) == "" {
		r = task.Profile.Roles["orchestrator"]
	}
	if strings.TrimSpace(r.Model) == "" {
		return fmt.Errorf("profile %q has no model configured for lens %q", task.ProfileName, kind)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	execFn, err := newLiveRoleExecutor(ctx, root, dir, task.Profile.Host)
	if err != nil {
		return err
	}
	res, err := execFn(roleName, r, prompt, false)
	if err != nil {
		return err
	}

	rawJSON, err := lenses.ExtractJSON(res.Message)
	if err != nil {
		return err
	}
	if err := validateLensOutput(kind, rawJSON, root, criteria); err != nil {
		return err
	}

	receipt := lensReceipt{
		TaskID:   task.ID,
		Lens:     kind,
		Role:     roleName,
		Model:    r.Model,
		Mode:     "live",
		Output:   rawJSON,
		Verified: true,
	}
	lensDir := filepath.Join(dir, "lenses")
	if err := os.MkdirAll(lensDir, 0o700); err != nil {
		return err
	}
	if err := writeJSON(lensDir, kind+".json", receipt); err != nil {
		return err
	}
	return encodeJSON(out, receipt)
}

func validateLensOutput(kind string, rawJSON []byte, workspaceRoot string, criteria []string) error {
	switch kind {
	case lenses.KindAnalyst:
		_, err := lenses.ValidateAnalyst(rawJSON)
		return err
	case lenses.KindArchitect:
		_, err := lenses.ValidateArchitect(rawJSON, workspaceRoot)
		return err
	case lenses.KindPlanner:
		_, err := lenses.ValidatePlanner(rawJSON)
		return err
	case lenses.KindQA:
		_, err := lenses.ValidateQA(rawJSON, criteria)
		return err
	default:
		return fmt.Errorf("unsupported lens %q", kind)
	}
}
