package workflow

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

type claudeProcess struct {
	executable  string
	prefix      []string
	dir         string
	idleTimeout time.Duration
}

type claudeResultPayload struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	Error   string `json:"error"`
	Usage   *struct {
		InputTokens          *int64 `json:"input_tokens"`
		CacheReadInputTokens *int64 `json:"cache_read_input_tokens"`
		OutputTokens         *int64 `json:"output_tokens"`
	} `json:"usage"`
}

func (p claudeProcess) runPrompt(ctx context.Context, argv []string, prompt string) (roleResult, error) {
	if p.executable == "" || len(argv) < 2 || argv[0] != "claude" {
		return roleResult{}, errors.New("Claude process requires an executable and prepared arguments")
	}
	args := append(append([]string(nil), p.prefix...), argv[1:]...)
	raw, stderrSnippet, err := runStreamingProcess(ctx, "Claude", "stream-json", p.executable, args, p.dir, []byte(prompt), p.idleTimeout)
	if err != nil {
		return roleResult{}, err
	}
	res, err := decodeClaudeStreamOutput(raw)
	if err != nil && stderrSnippet != "" {
		return roleResult{}, fmt.Errorf("%w%s", err, stderrSnippet)
	}
	return res, err
}

func decodeClaudeStreamOutput(raw []byte) (roleResult, error) {
	sawEvent := false
	var resultEvent *claudeResultPayload
	var streamErr string

	lines := bufio.NewScanner(bytes.NewReader(raw))
	lines.Buffer(make([]byte, 4096), maxCodexOutput+1)
	for lines.Scan() {
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 {
			continue
		}
		var frame claudeResultPayload
		if err := json.Unmarshal(line, &frame); err != nil || frame.Type == "" {
			if !sawEvent {
				return decodeClaudeResult(raw)
			}
			return roleResult{}, errors.New("invalid Claude stream-json event")
		}
		sawEvent = true
		switch frame.Type {
		case "result":
			if resultEvent != nil {
				return roleResult{}, errors.New("unexpected second Claude result event")
			}
			copyFrame := frame
			resultEvent = &copyFrame
		case "error":
			if msg := strings.TrimSpace(frame.Error); msg != "" {
				streamErr = msg
			} else if msg := strings.TrimSpace(frame.Result); msg != "" {
				streamErr = msg
			}
		}
	}
	if err := lines.Err(); err != nil {
		return roleResult{}, fmt.Errorf("read Claude stream: %w", err)
	}
	if !sawEvent {
		return decodeClaudeResult(raw)
	}
	if resultEvent == nil {
		if streamErr != "" {
			return roleResult{}, fmt.Errorf("Claude stream error: %s", streamErr)
		}
		return roleResult{}, errors.New("Claude exited without result event")
	}
	return validateClaudePayload(resultEvent)
}

func decodeClaudeResult(raw []byte) (roleResult, error) {
	var payload claudeResultPayload
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&payload); err != nil {
		return roleResult{}, errors.New("invalid Claude JSON result")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return roleResult{}, errors.New("invalid Claude JSON result")
	}
	return validateClaudePayload(&payload)
}

func validateClaudePayload(payload *claudeResultPayload) (roleResult, error) {
	if payload.IsError || strings.HasPrefix(strings.ToLower(strings.TrimSpace(payload.Subtype)), "error") {
		detail := strings.TrimSpace(payload.Error)
		if detail == "" {
			detail = strings.TrimSpace(payload.Result)
		}
		if detail != "" {
			return roleResult{}, fmt.Errorf("Claude reported error (%s): %s", payload.Subtype, detail)
		}
		return roleResult{}, fmt.Errorf("Claude reported error (%s)", payload.Subtype)
	}
	if strings.TrimSpace(payload.Result) == "" {
		return roleResult{}, errors.New("Claude completed without a response")
	}
	result := roleResult{Message: payload.Result}
	if payload.Usage != nil {
		result.Usage = &codexUsage{
			InputTokens:       payload.Usage.InputTokens,
			CachedInputTokens: payload.Usage.CacheReadInputTokens,
			OutputTokens:      payload.Usage.OutputTokens,
		}
	}
	return result, nil
}
