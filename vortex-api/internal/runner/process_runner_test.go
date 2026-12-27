package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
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
	_, err := r.Execute(context.Background(), "script-error-test", "throw new Error('boom')")
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "Error: boom") {
		t.Fatalf("error does not contain the script error: %v", err)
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
			if result.Output != float64(42) {
				t.Errorf("output is %v, want 42", result.Output)
			}
		}()
	}
	wg.Wait()
}
