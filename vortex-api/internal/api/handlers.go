// Package api provides HTTP handlers for the Vortex API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"

	"github.com/vortex/vortex-api/internal/runner"
	"github.com/vortex/vortex-api/internal/tracing"
)

// FunctionStore saves and loads function code.
type FunctionStore interface {
	SaveFunction(ctx context.Context, functionID, code string) error
	GetFunction(ctx context.Context, functionID string) (string, error)
	FunctionExists(ctx context.Context, functionID string) (bool, error)
}

// FunctionRunner runs function code.
type FunctionRunner interface {
	Execute(ctx context.Context, functionID, code string) (*runner.ExecutionResult, error)
	CurrentWorkers() int
	MaxWorkers() int
}

type Handler struct {
	Store  FunctionStore
	Runner FunctionRunner
}

func NewHandler(s FunctionStore, r FunctionRunner) *Handler {
	return &Handler{
		Store:  s,
		Runner: r,
	}
}

// maxDeployBytes is the largest request body that /deploy accepts.
const maxDeployBytes = 1 << 20

// IsFunctionID reports whether id has the form that /deploy returns.
func IsFunctionID(id string) bool {
	// Parse also accepts other spellings of a UUID, such as one in braces
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

// RegisterRoutes sets up the routes that need the API token.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Post("/deploy", h.HandleDeploy)
	r.Post("/execute/{functionID}", h.HandleExecute)
}

// DeployRequest is the request body for POST /deploy.
type DeployRequest struct {
	Code string `json:"code"`
}

// DeployResponse is the response body for POST /deploy.
type DeployResponse struct {
	FunctionID string `json:"function_id"`
}

// HandleDeploy handles POST /deploy.
func (h *Handler) HandleDeploy(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req DeployRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxDeployBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			WriteError(w, http.StatusRequestEntityTooLarge, "Request body is larger than 1 MB", err)
			return
		}
		WriteError(w, http.StatusBadRequest, "Invalid JSON body", err)
		return
	}

	if req.Code == "" {
		WriteError(w, http.StatusBadRequest, "Code cannot be empty", nil)
		return
	}

	functionID := uuid.New().String()
	tracing.SetFunctionID(ctx, functionID)

	if err := h.Store.SaveFunction(ctx, functionID, req.Code); err != nil {
		WriteError(w, http.StatusInternalServerError, "Failed to store function", err)
		return
	}

	WriteJSON(w, http.StatusCreated, DeployResponse{
		FunctionID: functionID,
	})

	log.Printf("Deployed function %s (%d bytes)", functionID, len(req.Code))
}

// ExecuteResponse is the response body for POST /execute/{functionID}.
type ExecuteResponse struct {
	Output          json.RawMessage   `json:"output"`
	Logs            []runner.LogEntry `json:"logs"`
	ExecutionTimeMs uint64            `json:"execution_time_ms"`
}

// HandleExecute handles POST /execute/{functionID}.
func (h *Handler) HandleExecute(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	functionID := chi.URLParam(r, "functionID")
	if !IsFunctionID(functionID) {
		tracing.SetOutcome(ctx, "invalid_id")
		WriteError(w, http.StatusBadRequest, "Invalid function ID", nil)
		return
	}
	tracing.SetFunctionID(ctx, functionID)

	loadCtx, loadSpan := tracing.Start(ctx, "load code")
	// For the early returns. A second End does nothing.
	defer loadSpan.End()

	exists, err := h.Store.FunctionExists(loadCtx, functionID)
	if err != nil {
		loadSpan.SetStatus(codes.Error, "")
		tracing.SetOutcome(ctx, "storage_error")
		WriteError(w, http.StatusInternalServerError, "Failed to check function", err)
		return
	}
	if !exists {
		tracing.SetOutcome(ctx, "not_found")
		WriteError(w, http.StatusNotFound, "Function not found", nil)
		return
	}

	code, err := h.Store.GetFunction(loadCtx, functionID)
	if err != nil {
		loadSpan.SetStatus(codes.Error, "")
		tracing.SetOutcome(ctx, "storage_error")
		WriteError(w, http.StatusInternalServerError, "Failed to retrieve function", err)
		return
	}
	loadSpan.End()

	result, err := h.Runner.Execute(ctx, functionID, code)
	if err != nil {
		if errors.Is(err, runner.ErrCapacityExceeded) {
			tracing.SetOutcome(ctx, "at_capacity")
			WriteError(w, http.StatusServiceUnavailable, "Server at capacity, try again later", err)
			return
		}
		if errors.Is(err, runner.ErrTimeout) {
			tracing.SetOutcome(ctx, "timeout")
			WriteError(w, http.StatusGatewayTimeout, "Function execution timed out", err)
			return
		}
		if errors.Is(err, runner.ErrOutputTooLarge) {
			tracing.SetOutcome(ctx, "output_too_large")
			WriteError(w, http.StatusUnprocessableEntity, "Function output is too large", err)
			return
		}
		tracing.SetOutcome(ctx, "runtime_error")
		WriteError(w, http.StatusInternalServerError, "Execution failed", err)
		return
	}

	tracing.SetExecutionTime(ctx, result.ExecutionTimeMs)
	if result.Error != "" {
		tracing.SetOutcome(ctx, "script_error")
		WriteJSON(w, http.StatusUnprocessableEntity, ScriptErrorResponse{
			ErrorResponse: ErrorResponse{
				Error:   http.StatusText(http.StatusUnprocessableEntity),
				Message: result.Error,
			},
			Logs:            result.Logs,
			ExecutionTimeMs: result.ExecutionTimeMs,
		})
		log.Printf("Function %s failed with a script error", functionID)
		return
	}

	tracing.SetOutcome(ctx, "success")
	WriteJSON(w, http.StatusOK, ExecuteResponse{
		Output:          result.Output,
		Logs:            result.Logs,
		ExecutionTimeMs: result.ExecutionTimeMs,
	})

	log.Printf("Executed function %s in %dms", functionID, result.ExecutionTimeMs)
}

// HealthResponse is the response for GET /health.
type HealthResponse struct {
	Status        string `json:"status"`
	ActiveWorkers int    `json:"active_workers"`
	MaxWorkers    int    `json:"max_workers"`
}

func (h *Handler) HandleHealth(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, HealthResponse{
		Status:        "healthy",
		ActiveWorkers: h.Runner.CurrentWorkers(),
		MaxWorkers:    h.Runner.MaxWorkers(),
	})
}
