package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecuteReturnsScriptErrors(t *testing.T) {
	// A fake runtime that reports a script error and exits 0
	fakeRuntime := filepath.Join(t.TempDir(), "runtime.sh")
	script := "#!/bin/sh\necho '{\"output\":null,\"error\":\"Error: boom\",\"logs\":[],\"execution_time_ms\":1}'\n"
	if err := os.WriteFile(fakeRuntime, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	r := NewProcessRunner(ProcessRunnerConfig{BinaryPath: fakeRuntime})
	_, err := r.Execute(context.Background(), "script-error-test", "throw new Error('boom')")
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "Error: boom") {
		t.Fatalf("error does not contain the script error: %v", err)
	}
}
