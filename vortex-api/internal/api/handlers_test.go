package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vortex/vortex-api/internal/runner"
)

const testID = "a1b2c3d4-e5f6-4890-abcd-ef1234567890"

// fakeStore keeps functions in memory.
type fakeStore struct {
	functions map[string]string
}

func (s *fakeStore) SaveFunction(ctx context.Context, functionID, code string) error {
	s.functions[functionID] = code
	return nil
}

func (s *fakeStore) GetFunction(ctx context.Context, functionID string) (string, error) {
	return s.functions[functionID], nil
}

func (s *fakeStore) FunctionExists(ctx context.Context, functionID string) (bool, error) {
	_, exists := s.functions[functionID]
	return exists, nil
}

// fakeRunner returns the same result for every call.
type fakeRunner struct {
	result *runner.ExecutionResult
	err    error
}

func (r *fakeRunner) Execute(ctx context.Context, functionID, code string) (*runner.ExecutionResult, error) {
	return r.result, r.err
}

func (r *fakeRunner) CurrentWorkers() int { return 0 }
func (r *fakeRunner) MaxWorkers() int     { return 10 }

// send makes a request to a handler that has one stored function.
func send(r *fakeRunner, method, path, body string) *httptest.ResponseRecorder {
	store := &fakeStore{functions: map[string]string{testID: "return 1;"}}
	router := chi.NewRouter()
	NewHandler(store, r).RegisterRoutes(router)

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(method, path, strings.NewReader(body)))
	return response
}

// bodyOfSize returns a valid deploy request with the given number of bytes.
func bodyOfSize(size int) string {
	const start, end = `{"code": "`, `"}`
	return start + strings.Repeat("a", size-len(start)-len(end)) + end
}

func TestDeployStatus(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		status int
	}{
		{"valid", `{"code": "return 1;"}`, http.StatusCreated},
		{"not JSON", `not json`, http.StatusBadRequest},
		{"empty code", `{"code": ""}`, http.StatusBadRequest},
		{"exactly 1 MB", bodyOfSize(maxDeployBytes), http.StatusCreated},
		{"over 1 MB", bodyOfSize(maxDeployBytes + 1), http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := send(&fakeRunner{}, "POST", "/deploy", tt.body)
			if response.Code != tt.status {
				t.Fatalf("status is %d, want %d: %s", response.Code, tt.status, response.Body)
			}
		})
	}
}

func TestExecuteStatus(t *testing.T) {
	missingID := "00000000-0000-4000-8000-000000000000"
	success := &runner.ExecutionResult{Output: json.RawMessage("1")}
	tests := []struct {
		name   string
		id     string
		runner *fakeRunner
		status int
	}{
		{"success", testID, &fakeRunner{result: success}, http.StatusOK},
		{"not a UUID", "abc", &fakeRunner{}, http.StatusBadRequest},
		{"UUID without dashes", strings.ReplaceAll(testID, "-", ""), &fakeRunner{}, http.StatusBadRequest},
		{"upper case UUID", strings.ToUpper(testID), &fakeRunner{}, http.StatusBadRequest},
		{"path in the ID", "..%2F" + testID, &fakeRunner{}, http.StatusBadRequest},
		{"unknown function", missingID, &fakeRunner{}, http.StatusNotFound},
		{"too much output", testID, &fakeRunner{err: runner.ErrOutputTooLarge}, http.StatusUnprocessableEntity},
		{"at capacity", testID, &fakeRunner{err: runner.ErrCapacityExceeded}, http.StatusServiceUnavailable},
		{"timeout", testID, &fakeRunner{err: runner.ErrTimeout}, http.StatusGatewayTimeout},
		{"runtime failure", testID, &fakeRunner{err: errors.New("crash")}, http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := send(tt.runner, "POST", "/execute/"+tt.id, "")
			if response.Code != tt.status {
				t.Fatalf("status is %d, want %d: %s", response.Code, tt.status, response.Body)
			}
		})
	}
}

func TestScriptErrorReturnsMessageAndLogs(t *testing.T) {
	failed := &runner.ExecutionResult{
		Error: "Error: boom",
		Logs:  []runner.LogEntry{{Level: "info", Message: "before"}},
	}
	response := send(&fakeRunner{result: failed}, "POST", "/execute/"+testID, "")
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status is %d, want 422: %s", response.Code, response.Body)
	}

	var body ScriptErrorResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Message != "Error: boom" {
		t.Errorf("message is %q, want the script error", body.Message)
	}
	if len(body.Logs) != 1 || body.Logs[0].Message != "before" {
		t.Errorf("logs are %v, want the line before the error", body.Logs)
	}
}
