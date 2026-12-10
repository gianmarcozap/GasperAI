package workflow

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxCodexOutput         = 4 << 20
	defaultRoleIdleTimeout = 3 * time.Minute
	maxRoleStderr          = 4096
)

type roleResult struct {
	Message string      `json:"message"`
	Usage   *codexUsage `json:"usage,omitempty"`
}

type codexUsage struct {
	InputTokens           *int64 `json:"input_tokens,omitempty"`
	CachedInputTokens     *int64 `json:"cached_input_tokens,omitempty"`
	OutputTokens          *int64 `json:"output_tokens,omitempty"`
	ReasoningOutputTokens *int64 `json:"reasoning_output_tokens,omitempty"`
}

type roleExecutor func(step simulationStep, task taskRecord) (roleResult, error)

type codexProcess struct {
	executable  string
	prefix      []string
	dir         string
	idleTimeout time.Duration
}

func (p codexProcess) run(ctx context.Context, step simulationStep, task taskRecord) (roleResult, error) {
	prompt := fmt.Sprintf("Role: %s\nObjective: %s\nNext step: %s\n", step.Role, task.Objective, task.NextStep)
	return p.runPrompt(ctx, step.Argv, prompt)
}

func (p codexProcess) runPrompt(ctx context.Context, argv []string, prompt string) (roleResult, error) {
	if p.executable == "" || len(argv) < 2 || argv[0] != "codex" {
		return roleResult{}, errors.New("Codex process requires an executable and prepared arguments")
	}
	args := append(append([]string(nil), p.prefix...), argv[1:]...)
	raw, stderrSnippet, err := runStreamingProcess(ctx, "Codex", "JSONL", p.executable, args, p.dir, []byte(prompt), p.idleTimeout)
	if err != nil {
		return roleResult{}, err
	}
	res, err := decodeCodexTurn(raw)
	if err != nil && stderrSnippet != "" {
		return roleResult{}, fmt.Errorf("%w%s", err, stderrSnippet)
	}
	return res, err
}

type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
	trunc bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return len(p), nil
	}
	avail := b.limit - b.buf.Len()
	if avail <= 0 {
		b.trunc = true
		return len(p), nil
	}
	if len(p) > avail {
		cut := avail
		for cut > 0 && !utf8.RuneStart(p[cut]) {
			cut--
		}
		if cut == 0 {
			cut = avail
		}
		b.buf.Write(p[:cut])
		b.trunc = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := strings.TrimSpace(b.buf.String())
	if b.trunc && s != "" {
		return s + "... (truncated)"
	}
	return s
}

func formatStderrSnippet(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return fmt.Sprintf(" (stderr: %s)", s)
}

func runStreamingProcess(ctx context.Context, label, outputLabel, executable string, args []string, dir string, stdin []byte, idleTimeout time.Duration) ([]byte, string, error) {
	if idleTimeout <= 0 {
		idleTimeout = defaultRoleIdleTimeout
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(stdin)
	var stderrBuf limitedBuffer
	stderrBuf.limit = maxRoleStderr
	cmd.Stderr = &stderrBuf

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", fmt.Errorf("open %s stdout: %w", label, err)
	}
	if err := cmd.Start(); err != nil {
		return nil, "", fmt.Errorf("start %s: %w", label, err)
	}

	type streamChunk struct {
		line []byte
		err  error
	}
	stop := make(chan struct{})
	var stopOnce sync.Once
	stopReader := func() { stopOnce.Do(func() { close(stop) }) }
	defer stopReader()

	lines := make(chan streamChunk, 16)
	go func() {
		defer close(lines)
		reader := bufio.NewReaderSize(io.LimitReader(stdout, maxCodexOutput+1), 64*1024)
		for {
			line, err := reader.ReadBytes('\n')
			if len(line) > 0 {
				select {
				case lines <- streamChunk{line: line}:
				case <-stop:
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					select {
					case lines <- streamChunk{err: err}:
					case <-stop:
					}
				}
				return
			}
		}
	}()

	var raw bytes.Buffer
	var readErr error
	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()

	resetTimer := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(idleTimeout)
	}

readLoop:
	for {
		select {
		case chunk, ok := <-lines:
			if !ok {
				break readLoop
			}
			if len(chunk.line) > 0 {
				if raw.Len()+len(chunk.line) > maxCodexOutput {
					stopReader()
					if cmd.Process != nil {
						_ = cmd.Process.Kill()
					}
					_ = cmd.Wait()
					return nil, "", fmt.Errorf("%s %s exceeds the output limit%s", label, outputLabel, formatStderrSnippet(stderrBuf.String()))
				}
				raw.Write(chunk.line)
				resetTimer()
			}
			if chunk.err != nil {
				readErr = chunk.err
			}
		case <-timer.C:
			stopReader()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			return nil, "", fmt.Errorf("%s process idle timeout after %s%s", label, idleTimeout, formatStderrSnippet(stderrBuf.String()))
		case <-ctx.Done():
			stopReader()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			return nil, "", fmt.Errorf("%s process interrupted: %w%s", label, ctx.Err(), formatStderrSnippet(stderrBuf.String()))
		}
	}

	waitErr := cmd.Wait()
	snippet := formatStderrSnippet(stderrBuf.String())
	if err := ctx.Err(); err != nil {
		return nil, "", fmt.Errorf("%s process interrupted: %w%s", label, err, snippet)
	}
	if readErr != nil {
		return nil, "", fmt.Errorf("read %s stdout: %w%s", label, readErr, snippet)
	}
	if waitErr != nil {
		return nil, "", fmt.Errorf("%s process failed: %w%s", label, waitErr, snippet)
	}
	return raw.Bytes(), snippet, nil
}

func decodeCodexTurn(raw []byte) (roleResult, error) {
	var result roleResult
	completed := false
	lines := bufio.NewScanner(bytes.NewReader(raw))
	lines.Buffer(make([]byte, 4096), maxCodexOutput+1)
	for lines.Scan() {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		var event struct {
			Type  string      `json:"type"`
			Usage *codexUsage `json:"usage"`
			Item  struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if err := json.Unmarshal(lines.Bytes(), &event); err != nil || event.Type == "" {
			return roleResult{}, errors.New("invalid Codex JSONL event")
		}
		switch event.Type {
		case "item.completed":
			if !completed && event.Item.Type == "agent_message" {
				result.Message = event.Item.Text
			}
		case "turn.completed":
			if completed {
				return roleResult{}, errors.New("unexpected second Codex turn")
			}
			completed = true
			result.Usage = event.Usage
		case "turn.failed":
			return roleResult{}, errors.New("Codex reported turn.failed")
		}
	}
	if err := lines.Err(); err != nil {
		return roleResult{}, fmt.Errorf("read Codex events: %w", err)
	}
	if !completed {
		return roleResult{}, errors.New("Codex exited without turn.completed")
	}
	if strings.TrimSpace(result.Message) == "" {
		return roleResult{}, errors.New("Codex completed without a final agent message")
	}
	return result, nil
}
