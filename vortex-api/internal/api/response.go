package api

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/vortex/vortex-api/internal/runner"
)

type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

// ScriptErrorResponse is returned when the function itself failed.
type ScriptErrorResponse struct {
	ErrorResponse
	Logs            []runner.LogEntry `json:"logs"`
	ExecutionTimeMs uint64            `json:"execution_time_ms"`
}

func WriteJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("Failed to encode JSON response: %v", err)
	}
}

// WriteError logs err, but sends only the message, because err can hold internal details.
func WriteError(w http.ResponseWriter, status int, message string, err error) {
	resp := ErrorResponse{
		Error:   http.StatusText(status),
		Message: message,
	}

	if err != nil {
		log.Printf("API Error [%d]: %s - %v", status, message, err)
	} else {
		log.Printf("API Error [%d]: %s", status, message)
	}

	WriteJSON(w, status, resp)
}
