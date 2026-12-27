// Package runner runs JavaScript functions in separate vortex-runtime processes.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"time"

	"go.opentelemetry.io/otel/codes"

	"github.com/vortex/vortex-api/internal/tracing"
)

// ExecutionResult is the JSON that vortex-runtime prints.
type ExecutionResult struct {
	// Kept as text, because a decoded list of numbers takes about 30 times more memory
	Output          json.RawMessage `json:"output"`
	Error           string          `json:"error"` // set when the script failed
	Logs            []LogEntry      `json:"logs"`
	ExecutionTimeMs uint64          `json:"execution_time_ms"`
}

// LogEntry is one line of console output.
type LogEntry struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Message   string `json:"message"`
	TraceID   string `json:"trace_id,omitempty"` // empty when tracing is off
}

// Errors that the API turns into specific status codes.
var (
	// ErrCapacityExceeded means every worker slot is in use.
	ErrCapacityExceeded = errors.New("execution capacity exceeded")

	// ErrTimeout means the function ran past its time limit.
	ErrTimeout = errors.New("execution timeout")

	// ErrOutputTooLarge means the process printed more than maxOutputBytes.
	ErrOutputTooLarge = errors.New("function output is too large")
)

// ProcessRunner runs each call in its own process, up to a fixed number at once.
//
// The timeout stops runaway processes, which would hold a worker slot forever.
// Zombies are a different problem: a zombie has exited, but its parent has not
// waited for it. cmd.Run always waits, so no zombies are left behind.
type ProcessRunner struct {
	binaryPath     string
	semaphore      chan struct{} // holds one item per running process
	defaultTimeout time.Duration
	redisURL       string // empty when live logs are off
}

// ProcessRunnerConfig holds the settings of a ProcessRunner.
type ProcessRunnerConfig struct {
	BinaryPath     string
	MaxConcurrent  int           // most processes at once
	DefaultTimeout time.Duration // time limit for one call
	RedisURL       string        // optional, for live logs
}

// NewProcessRunner creates a runner. Missing limits get default values.
func NewProcessRunner(cfg ProcessRunnerConfig) *ProcessRunner {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 10
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 5 * time.Second
	}

	return &ProcessRunner{
		binaryPath:     cfg.BinaryPath,
		semaphore:      make(chan struct{}, cfg.MaxConcurrent),
		defaultTimeout: cfg.DefaultTimeout,
		redisURL:       cfg.RedisURL,
	}
}

// Execute runs the code in a new process and returns its result.
//
// An error in the script is not a Go error. It is reported in ExecutionResult.Error.
func (r *ProcessRunner) Execute(ctx context.Context, functionID, code string) (*ExecutionResult, error) {
	if !r.getSlot(ctx) {
		log.Printf("Worker pool full, rejecting execution for function %s", functionID)
		return nil, ErrCapacityExceeded
	}
	defer func() { <-r.semaphore }()

	// The process is killed when this context ends
	execCtx, cancel := context.WithTimeout(ctx, r.defaultTimeout)
	defer cancel()

	// A dash tells the runtime to read the code from stdin
	args := []string{"-"}
	if r.redisURL != "" {
		args = append(args, "--redis-url", r.redisURL, "--function-id", functionID)
	}
	if traceID := tracing.TraceID(ctx); traceID != "" {
		args = append(args, "--trace-id", traceID)
	}
	cmd := exec.CommandContext(execCtx, r.binaryPath, args...)

	// Not nil, because nil would pass on the storage password and the API token
	cmd.Env = []string{}

	// Not a temp file, because parallel calls to one function would share it
	cmd.Stdin = strings.NewReader(code)

	// cancel kills the process
	stdout := &limitedBuffer{stop: cancel}
	stderr := &limitedBuffer{stop: cancel}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	log.Printf("Executing function %s via %s", functionID, r.binaryPath)
	startTime := time.Now()

	_, span := tracing.Start(ctx, "run process")
	err := cmd.Run()
	if err != nil {
		// Without the error, because it can hold output of the process
		span.SetStatus(codes.Error, "")
	}
	span.End()
	elapsed := time.Since(startTime)

	if stdout.exceeded || stderr.exceeded {
		log.Printf("Function %s printed more than %d bytes and was stopped", functionID, maxOutputBytes)
		return nil, ErrOutputTooLarge
	}

	if err != nil {
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			log.Printf("Function %s timed out after %v", functionID, elapsed)
			return nil, ErrTimeout
		}

		if errors.Is(ctx.Err(), context.Canceled) {
			log.Printf("Function %s cancelled by caller after %v", functionID, elapsed)
			return nil, ctx.Err()
		}

		log.Printf("Function %s failed after %v: %v\nStderr: %s",
			functionID, elapsed, err, stderr.data.String())
		return nil, fmt.Errorf("execution failed: %w\nStderr: %s", err, stderr.data.String())
	}

	log.Printf("Function %s completed in %v", functionID, elapsed)

	var result ExecutionResult
	if err := json.Unmarshal(stdout.data.Bytes(), &result); err != nil {
		log.Printf("Failed to parse output for function %s: %v\nStdout: %s",
			functionID, err, stdout.data.String())
		return nil, fmt.Errorf("failed to parse runtime output: %w", err)
	}

	return &result, nil
}

// getSlot takes a worker slot if one is free. The caller must give it back.
func (r *ProcessRunner) getSlot(ctx context.Context) bool {
	_, span := tracing.Start(ctx, "get slot")
	defer span.End()

	// Fails at once when every slot is taken, so waiting calls cannot pile up
	select {
	case r.semaphore <- struct{}{}:
		return true
	default:
		span.SetStatus(codes.Error, "")
		return false
	}
}

// CurrentWorkers returns the number of currently running executions.
func (r *ProcessRunner) CurrentWorkers() int {
	return len(r.semaphore)
}

// MaxWorkers returns the maximum concurrent worker capacity.
func (r *ProcessRunner) MaxWorkers() int {
	return cap(r.semaphore)
}
