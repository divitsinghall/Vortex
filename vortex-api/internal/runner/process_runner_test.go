package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// writeFakeRuntime saves a shell script that stands in for vortex-runtime.
func writeFakeRuntime(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runtime.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExecuteReturnsScriptErrors(t *testing.T) {
	// A fake runtime that reports a script error and exits 0
	fakeRuntime := writeFakeRuntime(t,
		`echo '{"output":null,"error":"Error: boom","logs":[],"execution_time_ms":1}'`)

	r := NewProcessRunner(ProcessRunnerConfig{BinaryPath: fakeRuntime})
	result, err := r.Execute(context.Background(), "script-error-test", "throw new Error('boom')")
	if err != nil {
		t.Fatal(err)
	}
	if result.Error != "Error: boom" {
		t.Fatalf("error is %q, want the script error", result.Error)
	}
}

func TestRuntimeDoesNotInheritSecrets(t *testing.T) {
	t.Setenv("MINIO_SECRET_KEY", "secret")
	fakeRuntime := writeFakeRuntime(t,
		`echo "{\"output\":\"$MINIO_SECRET_KEY\",\"logs\":[],\"execution_time_ms\":1}"`)

	r := NewProcessRunner(ProcessRunnerConfig{BinaryPath: fakeRuntime})
	result, err := r.Execute(context.Background(), "env-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Output) != `""` {
		t.Fatalf("the runtime can read %s from the environment", result.Output)
	}
}

func TestParallelCallsToOneFunction(t *testing.T) {
	// A fake runtime that starts slowly and returns its code as the output
	fakeRuntime := writeFakeRuntime(t, `sleep 0.0$(($$ % 10))
code=$(cat)
echo "{\"output\":$code,\"logs\":[],\"execution_time_ms\":1}"`)

	const calls = 10
	r := NewProcessRunner(ProcessRunnerConfig{BinaryPath: fakeRuntime, MaxConcurrent: calls})

	var wg sync.WaitGroup
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := r.Execute(context.Background(), "parallel-test", "42")
			if err != nil {
				t.Errorf("call failed: %v", err)
				return
			}
			if string(result.Output) != "42" {
				t.Errorf("output is %s, want 42", result.Output)
			}
		}()
	}
	wg.Wait()
}

func TestExecuteStopsTooMuchOutput(t *testing.T) {
	tests := []struct {
		name   string
		script string
	}{
		{"stdout", "exec yes"},
		{"stderr", "exec yes >&2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewProcessRunner(ProcessRunnerConfig{BinaryPath: writeFakeRuntime(t, tt.script)})
			start := time.Now()
			_, err := r.Execute(context.Background(), "output-test", "")
			if !errors.Is(err, ErrOutputTooLarge) {
				t.Fatalf("error is %v, want ErrOutputTooLarge", err)
			}
			// Much sooner than the 5 second timeout, so the process was killed
			if time.Since(start) > 3*time.Second {
				t.Fatal("the process was not stopped early")
			}
		})
	}
}
