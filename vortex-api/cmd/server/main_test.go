package main

import (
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
	"github.com/vortex/vortex-api/internal/ws"
)

const testStream = "/ws/a1b2c3d4-e5f6-4890-abcd-ef1234567890"

// startServer runs the real routes. No Redis is needed, because these tests only
// check the WebSocket connection itself.
func startServer(t *testing.T, restTimeout time.Duration) string {
	t.Helper()
	redisClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	wsHandler := ws.NewHandler(redisClient, []string{"http://localhost:3000"})
	server := httptest.NewServer(newRouter(api.NewHandler(nil, nil), wsHandler, restTimeout))
	t.Cleanup(func() {
		server.Close()
		redisClient.Close()
	})
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

func TestLogStreamOutlivesRestTimeout(t *testing.T) {
	url := startServer(t, 100*time.Millisecond)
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
	url := startServer(t, time.Second)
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
