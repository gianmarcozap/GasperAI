package catalog

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

const maxCodexCatalogBytes = 1 << 20

type CodexCatalogModel struct {
	Slug                     string `json:"slug"`
	SupportedReasoningLevels []struct {
		Effort string `json:"effort"`
	} `json:"supported_reasoning_levels"`
}

var CodexEffortOrder = [...]string{"low", "medium", "high", "xhigh", "max", "ultra"}

func (entry CodexCatalogModel) Efforts() []string {
	var efforts []string
	advertised := make(map[string]bool, len(entry.SupportedReasoningLevels))
	for _, level := range entry.SupportedReasoningLevels {
		advertised[level.Effort] = true
	}
	for _, effort := range CodexEffortOrder {
		if advertised[effort] {
			efforts = append(efforts, effort)
		}
	}
	return efforts
}

func CheckCodexEffort(path, model, effort string) (string, error) {
	models, err := ReadCodexCatalog(path)
	if err != nil {
		return "", err
	}
	if effort == "" {
		return "not_configured", nil
	}
	var match *CodexCatalogModel
	for i := range models {
		if strings.TrimSpace(models[i].Slug) != model {
			continue
		}
		if match != nil {
			return "", fmt.Errorf("catalog has multiple entries for Codex model %q", model)
		}
		match = &models[i]
	}
	if match == nil {
		return "unknown", nil
	}
	efforts := match.Efforts()
	if len(efforts) == 0 {
		return "unknown", nil
	}
	if !slices.Contains(efforts, effort) {
		return "", fmt.Errorf("Codex model %q does not advertise effort %q; advertised efforts: %s", model, effort, strings.Join(efforts, ", "))
	}
	return "supported", nil
}

func ReadCodexCatalog(path string) ([]CodexCatalogModel, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read Codex catalog: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Codex catalog must be a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read Codex catalog: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCodexCatalogBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read Codex catalog: %w", err)
	}
	if len(data) > maxCodexCatalogBytes {
		return nil, fmt.Errorf("Codex catalog exceeds 1 MiB")
	}
	var catalog struct {
		Models []CodexCatalogModel `json:"models"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, fmt.Errorf("decode Codex catalog: %w", err)
	}
	if catalog.Models == nil {
		return nil, fmt.Errorf("Codex catalog requires a models array")
	}
	return catalog.Models, nil
}
