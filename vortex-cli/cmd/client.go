package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"time"
)

// postJSON sends a request to the API, with the API token if VORTEX_API_TOKEN is set.
func postJSON(path string, body []byte, timeout time.Duration) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, apiURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token := os.Getenv("VORTEX_API_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	client := &http.Client{Timeout: timeout}
	return client.Do(req)
}

// errorMessage returns the message from an API error response, or an empty string.
func errorMessage(body []byte) string {
	var errResp struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &errResp) != nil {
		return ""
	}
	return errResp.Message
}
