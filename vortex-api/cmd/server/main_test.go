package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/vortex/vortex-api/internal/api"
	"github.com/vortex/vortex-api/internal/runner"
	"github.com/vortex/vortex-api/internal/ws"
)

const (
	testID     = "a1b2c3d4-e5f6-4890-abcd-ef1234567890"
	testStream = "/ws/" + testID
)

const testToken = "correct-token"

// emptyStore has no functions, so an allowed call to /execute returns 404.
type emptyStore struct{}

func (emptyStore) SaveFunction(ctx context.Context, functionID, code string) error { return nil }
func (emptyStore) GetFunction(ctx context.Context, functionID string) (string, error) {
	return "", nil
}
func (emptyStore) FunctionExists(ctx context.Context, functionID string) (bool, error) {
	return false, nil
}

// startServer runs the real routes. No Redis is needed, because these tests only
// check the WebSocket connection itself.
func startServer(t *testing.T, apiToken string, restTimeout time.Duration) string {
	t.Helper()
	redisClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	wsHandler := ws.NewHandler(redisClient, []string{"http://localhost:3000"}, apiToken != "")
	handler := api.NewHandler(emptyStore{}, runner.NewProcessRunner(runner.ProcessRunnerConfig{}))
	server := httptest.NewServer(newRouter(handler, wsHandler, apiToken, restTimeout))
	t.Cleanup(func() {
		server.Close()
		redisClient.Close()
	})
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

func TestLogStreamOutlivesRestTimeout(t *testing.T) {
	url := startServer(t, "", 100*time.Millisecond)
	conn, _, err := websocket.DefaultDialer.Dial(url+testStream, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Nothing is sent, so the read must stop at our deadline and not because the server left
	conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	_, _, err = conn.ReadMessage()
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("the stream was closed: %v", err)
	}
}

func TestLogStreamChecksOrigin(t *testing.T) {
	url := startServer(t, "", time.Second)
	tests := []struct {
		name    string
		origin  string
		allowed bool
	}{
		{"dashboard", "http://localhost:3000", true},
		{"no origin, not a browser", "", true},
		{"other site", "http://evil.example", false},
		{"other port", "http://localhost:4000", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := http.Header{}
			if tt.origin != "" {
				header.Set("Origin", tt.origin)
			}
			conn, response, err := websocket.DefaultDialer.Dial(url+testStream, header)
			if tt.allowed {
				if err != nil {
					t.Fatalf("connection was refused: %v", err)
				}
				conn.Close()
				return
			}
			if err == nil {
				conn.Close()
				t.Fatal("connection was allowed")
			}
			if response == nil || response.StatusCode != http.StatusForbidden {
				t.Fatalf("want status 403, got %v", err)
			}
		})
	}
}

// post sends a request to the REST API and returns the status and the body.
func post(t *testing.T, wsURL, path, authorization, body string) (int, []byte) {
	t.Helper()
	url := "http" + strings.TrimPrefix(wsURL, "ws") + path
	request, err := http.NewRequest("POST", url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var data bytes.Buffer
	if _, err := data.ReadFrom(response.Body); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, data.Bytes()
}

// getTicket asks for a ticket for the test function.
func getTicket(t *testing.T, wsURL, authorization string) string {
	t.Helper()
	status, body := post(t, wsURL, "/ws-ticket/"+testID, authorization, "")
	if status != http.StatusOK {
		t.Fatalf("status is %d, want 200: %s", status, body)
	}
	var ticket ws.TicketResponse
	if err := json.Unmarshal(body, &ticket); err != nil {
		t.Fatal(err)
	}
	return ticket.Ticket
}

// dialStatus opens a log stream and returns the status of the handshake.
func dialStatus(t *testing.T, url string) int {
	t.Helper()
	conn, response, err := websocket.DefaultDialer.Dial(url, nil)
	if err == nil {
		conn.Close()
	}
	if response == nil {
		t.Fatal(err)
	}
	return response.StatusCode
}

func TestTokenIsRequired(t *testing.T) {
	url := startServer(t, testToken, time.Second)
	routes := []struct {
		path    string
		allowed int // status with the correct token
	}{
		{"/deploy", http.StatusCreated},
		{"/execute/" + testID, http.StatusNotFound},
		{"/ws-ticket/" + testID, http.StatusOK},
	}
	tokens := []struct {
		name          string
		authorization string
		correct       bool
	}{
		{"missing", "", false},
		{"wrong", "Bearer wrong-token", false},
		{"start of the token", "Bearer correct", false},
		{"empty", "Bearer ", false},
		{"no Bearer", testToken, false},
		{"correct", "Bearer " + testToken, true},
	}
	for _, route := range routes {
		for _, tt := range tokens {
			t.Run(route.path+" "+tt.name, func(t *testing.T) {
				want := http.StatusUnauthorized
				if tt.correct {
					want = route.allowed
				}
				status, body := post(t, url, route.path, tt.authorization, `{"code": "return 1;"}`)
				if status != want {
					t.Fatalf("status is %d, want %d: %s", status, want, body)
				}
			})
		}
	}
}

func TestHealthNeedsNoToken(t *testing.T) {
	url := startServer(t, testToken, time.Second)
	response, err := http.Get("http" + strings.TrimPrefix(url, "ws") + "/health")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status is %d, want 200", response.StatusCode)
	}
}

func TestLogStreamNeedsATicket(t *testing.T) {
	url := startServer(t, testToken, time.Second)
	authorization := "Bearer " + testToken

	if status := dialStatus(t, url+testStream); status != http.StatusUnauthorized {
		t.Errorf("status without a ticket is %d, want 401", status)
	}

	ticket := getTicket(t, url, authorization)
	if status := dialStatus(t, url+testStream+"?ticket="+ticket); status != http.StatusSwitchingProtocols {
		t.Errorf("status with a ticket is %d, want 101", status)
	}
	if status := dialStatus(t, url+testStream+"?ticket="+ticket); status != http.StatusUnauthorized {
		t.Errorf("status with a used ticket is %d, want 401", status)
	}

	other := "/ws/00000000-0000-4000-8000-000000000000?ticket=" + getTicket(t, url, authorization)
	if status := dialStatus(t, url+other); status != http.StatusUnauthorized {
		t.Errorf("status with a ticket for another function is %d, want 401", status)
	}
}

func TestNothingIsCheckedWithoutAToken(t *testing.T) {
	url := startServer(t, "", time.Second)
	if status, body := post(t, url, "/deploy", "", `{"code": "return 1;"}`); status != http.StatusCreated {
		t.Errorf("deploy status is %d, want 201: %s", status, body)
	}
	if status, body := post(t, url, "/execute/"+testID, "", ""); status != http.StatusNotFound {
		t.Errorf("execute status is %d, want 404: %s", status, body)
	}
	if ticket := getTicket(t, url, ""); ticket != "" {
		t.Error("a ticket was created although none is needed")
	}
	if status := dialStatus(t, url+testStream); status != http.StatusSwitchingProtocols {
		t.Errorf("log stream status is %d, want 101", status)
	}
}

func TestLogStreamChecksTheFunctionID(t *testing.T) {
	url := startServer(t, "", time.Second)
	if status := dialStatus(t, url+"/ws/not-a-uuid"); status != http.StatusBadRequest {
		t.Fatalf("status is %d, want 400", status)
	}
}

func TestRequestLogHidesTheTicket(t *testing.T) {
	var out bytes.Buffer
	seen := ""
	handler := requestLogger(&out)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Query().Get("ticket")
	}))
	request := httptest.NewRequest("GET", testStream+"?ticket=secret-ticket", nil)
	request.Header.Set("Authorization", "Bearer secret-token")
	handler.ServeHTTP(httptest.NewRecorder(), request)

	if seen != "secret-ticket" {
		t.Errorf("the handler got ticket %q", seen)
	}
	if !strings.Contains(out.String(), testStream) {
		t.Errorf("the path is missing from the log: %s", out.String())
	}
	if strings.Contains(out.String(), "secret") {
		t.Errorf("the log has a secret: %s", out.String())
	}
}
