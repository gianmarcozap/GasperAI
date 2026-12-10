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

type antigravityProcess struct {
	executable  string
	prefix      []string
	dir         string
	idleTimeout time.Duration
}

type antigravityResultPayload struct {
	Status   string `json:"status"`
	Response string `json:"response"`
	Error    string `json:"error"`
	Usage    *struct {
		InputTokens     *int64 `json:"input_tokens"`
		OutputTokens    *int64 `json:"output_tokens"`
		ThinkingTokens  *int64 `json:"thinking_tokens"`
		CacheReadTokens *int64 `json:"cache_read_tokens"`
	} `json:"usage"`
}

func (p antigravityProcess) runPrompt(ctx context.Context, argv []string, prompt string) (roleResult, error) {
	if p.executable == "" || len(argv) < 2 || argv[0] != "agy" {
		return roleResult{}, errors.New("Antigravity process requires an executable and prepared arguments")
	}
	input, err := encodeAntigravityStreamInput(prompt)
	if err != nil {
		return roleResult{}, fmt.Errorf("encode Antigravity input: %w", err)
	}
	args := append(append([]string(nil), p.prefix...), argv[1:]...)
	raw, stderrSnippet, err := runStreamingProcess(ctx, "Antigravity", "JSON", p.executable, args, p.dir, input, p.idleTimeout)
	if err != nil {
		return roleResult{}, err
	}
	res, err := decodeAntigravityStreamOutput(raw)
	if err != nil && stderrSnippet != "" {
		return roleResult{}, fmt.Errorf("%w%s", err, stderrSnippet)
	}
	return res, err
}

func encodeAntigravityStreamInput(prompt string) ([]byte, error) {
	payload := struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}{
		Event: "user",
	}
	payload.Message.Content = prompt
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func decodeAntigravityStreamOutput(raw []byte) (roleResult, error) {
	sawEvent := false
	var resultEvent *antigravityResultPayload
	var streamErr string

	lines := bufio.NewScanner(bytes.NewReader(raw))
	lines.Buffer(make([]byte, 4096), maxCodexOutput+1)
	for lines.Scan() {
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 {
			continue
		}
		var frame struct {
			Event  string                    `json:"event"`
			Error  string                    `json:"error"`
			Result *antigravityResultPayload `json:"result"`
		}
		if err := json.Unmarshal(line, &frame); err != nil || frame.Event == "" {
			if !sawEvent {
				return decodeAntigravityResult(raw)
			}
			return roleResult{}, errors.New("invalid Antigravity stream-json event")
		}
		sawEvent = true
		switch frame.Event {
		case "result":
			if frame.Result == nil {
				return roleResult{}, errors.New("Antigravity result event missing result payload")
			}
			if resultEvent != nil {
				return roleResult{}, errors.New("unexpected second Antigravity result event")
			}
			resultEvent = frame.Result
		case "error":
			if msg := strings.TrimSpace(frame.Error); msg != "" {
				streamErr = msg
			}
		}
	}
	if err := lines.Err(); err != nil {
		return roleResult{}, fmt.Errorf("read Antigravity stream: %w", err)
	}
	if !sawEvent {
		return decodeAntigravityResult(raw)
	}
	if resultEvent == nil {
		if streamErr != "" {
			return roleResult{}, fmt.Errorf("Antigravity stream error: %s", streamErr)
		}
		return roleResult{}, errors.New("Antigravity exited without result event")
	}
	return validateAntigravityPayload(resultEvent)
}

func decodeAntigravityResult(raw []byte) (roleResult, error) {
	var payload antigravityResultPayload
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&payload); err != nil {
		return roleResult{}, errors.New("invalid Antigravity JSON result")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return roleResult{}, errors.New("invalid Antigravity JSON result")
	}
	return validateAntigravityPayload(&payload)
}

func validateAntigravityPayload(payload *antigravityResultPayload) (roleResult, error) {
	if !strings.EqualFold(strings.TrimSpace(payload.Status), "SUCCESS") {
		if detail := strings.TrimSpace(payload.Error); detail != "" {
			return roleResult{}, fmt.Errorf("Antigravity reported status %q: %s", payload.Status, detail)
		}
		return roleResult{}, fmt.Errorf("Antigravity reported status %q", payload.Status)
	}
	if strings.TrimSpace(payload.Response) == "" {
		return roleResult{}, errors.New("Antigravity completed without a response")
	}
	result := roleResult{Message: payload.Response}
	if payload.Usage != nil {
		result.Usage = &codexUsage{
			InputTokens:           payload.Usage.InputTokens,
			CachedInputTokens:     payload.Usage.CacheReadTokens,
			OutputTokens:          payload.Usage.OutputTokens,
			ReasoningOutputTokens: payload.Usage.ThinkingTokens,
		}
	}
	return result, nil
}
