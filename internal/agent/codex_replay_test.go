package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexFallbackPreservesCompletedWork(t *testing.T) {
	defer withFastBackoff(t)()
	for _, tc := range []struct {
		name, event, failure string
		fallback             bool
	}{
		{"quota_before_work", "", "quota exhausted", true},
		{"quota_during_tool", `{"type":"item.started","item":{"id":"a","type":"command_execution"}}`, "quota exhausted", false},
		{"quota_after_tool", `{"type":"item.completed","item":{"id":"a","type":"command_execution"}}`, "quota exhausted", false},
		{"quota_after_answer", `{"type":"item.completed","item":{"type":"agent_message","text":"already answered"}}`, "quota exhausted", false},
		{"transient_after_tool", `{"type":"item.completed","item":{"id":"a","type":"file_change"}}`, "service_unavailable 503", false},
		{"quota_after_reasoning_only", `{"type":"item.completed","item":{"id":"a","type":"reasoning"}}`, "quota exhausted", true},
		{"quota_after_todo_only", `{"type":"item.updated","item":{"id":"a","type":"todo_list","items":[]}}`, "quota exhausted", true},
		{"quota_after_error_item", `{"type":"item.completed","item":{"id":"a","type":"error","message":"quota exhausted"}}`, "quota exhausted", true},
		{"quota_during_collaboration", `{"type":"item.started","item":{"id":"a","type":"collab_tool_call"}}`, "quota exhausted", false},
		{"quota_after_unknown_update", `{"type":"item.updated","item":{"id":"a","type":"future_tool_call"}}`, "quota exhausted", false},
		{"quota_after_malformed_record", `{"type":"item.started"`, "quota exhausted", false},
	} {
		// The quota-aware switch is a second automatic replay path; it must
		// honor the same guard as the launch fallback.
		for _, quotaSwitch := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/quota_switch=%t", tc.name, quotaSwitch), func(t *testing.T) {
				dir := t.TempDir()
				errEvent := `{"type":"error","message":"` + tc.failure + `"}`
				first := writeFakeCodex(t, t.TempDir(), "#!/bin/sh\necho attempt >> attempts.txt\nprintf '%s\\n' '"+tc.event+"' '"+errEvent+"'\nexit 1\n", "@echo off\r\necho attempt >> attempts.txt\r\necho("+tc.event+"\r\necho("+errEvent+"\r\nexit /b 1\r\n")
				second := writeFakeCodex(t, t.TempDir(), "#!/bin/sh\necho replay > replay.txt\necho '{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"fallback answer\"}}'\n", "@echo off\r\necho replay > replay.txt\r\necho {\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"fallback answer\"}}\r\n")
				var opts []FallbackOption
				if quotaSwitch {
					opts = append(opts, WithQuotaSwitch("codex"))
				}
				result, err := NewFallback([]Agent{&codexAgent{bin: first}, &codexAgent{bin: second}}, opts...).Run(context.Background(), RunOpts{Prompt: "perform the operation", CWD: dir})
				if tc.fallback {
					if err != nil || result == nil || result.Text != "fallback answer" {
						t.Fatalf("quota before work did not fall back: result=%+v err=%v", result, err)
					}
				} else {
					if err == nil || !strings.Contains(err.Error(), tc.failure) {
						t.Fatalf("expected original failure without replay, got result=%+v err=%v", result, err)
					}
					if _, statErr := os.Stat(filepath.Join(dir, "replay.txt")); !os.IsNotExist(statErr) {
						t.Fatalf("fallback replayed completed work: %v", statErr)
					}
				}
				attempts, readErr := os.ReadFile(filepath.Join(dir, "attempts.txt"))
				if readErr != nil || strings.Count(string(attempts), "attempt") != 1 {
					t.Fatalf("original operation was retried: %q, %v", attempts, readErr)
				}
			})
		}
	}
}

func TestFallbackCancellationDoesNotStartAnotherAgent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failure := errors.New("codex exited: signal: killed")
	first := &fallbackTestAgent{name: "codex", run: func() (*Result, error) {
		cancel()
		return nil, failure
	}}
	second := &fallbackTestAgent{name: "pi", run: func() (*Result, error) {
		t.Fatal("started another agent after cancellation")
		return nil, nil
	}}
	if _, err := NewFallback([]Agent{first, second}).Run(ctx, RunOpts{}); err != failure {
		t.Fatalf("original cancellation failure lost: %v", err)
	}
}

func TestPiToolActivityBlocksTransientRetry(t *testing.T) {
	defer withFastBackoff(t)()
	for _, tc := range []struct {
		name, event string
		retried     bool
	}{
		{"before_work", "", true},
		{"after_tool", `{"type":"tool_execution_start","toolName":"bash"}`, false},
		{"after_unnamed_tool", `{"type":"tool_execution_end","tool":"bash"}`, false},
		{"after_output_tool_only", `{"type":"tool_execution_start","toolName":"no_mistakes_output"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := t.TempDir()
			bin := writeFakePi(t, t.TempDir(), "#!/bin/sh\ncat > /dev/null\necho attempt >> attempts.txt\nprintf '%s\\n' '"+tc.event+"'\necho 'fetch failed' >&2\nexit 1\n",
				"@echo off\r\nmore > nul\r\necho attempt >> attempts.txt\r\necho("+tc.event+"\r\necho fetch failed 1>&2\r\nexit /b 1\r\n")
			_, err := (&piAgent{bin: bin}).Run(context.Background(), RunOpts{Prompt: "fix", CWD: cwd})
			if err == nil || IsReplayUnsafeError(err) == tc.retried {
				t.Fatalf("err = %v, want replay-unsafe=%t", err, !tc.retried)
			}
			attempts, readErr := os.ReadFile(filepath.Join(cwd, "attempts.txt"))
			if got := strings.Count(string(attempts), "attempt"); readErr != nil || (got > 1) != tc.retried {
				t.Fatalf("Pi invocations = %d (%v), want retried=%t", got, readErr, tc.retried)
			}
		})
	}
}
