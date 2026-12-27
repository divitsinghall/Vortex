package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/vortex/vortex-api/internal/api"
	"github.com/vortex/vortex-api/internal/runner"
	"github.com/vortex/vortex-api/internal/ws"
)

// oneFunctionStore has the test function, whose code must never be in a span.
type oneFunctionStore struct{ emptyStore }

func (oneFunctionStore) GetFunction(ctx context.Context, functionID string) (string, error) {
	return "secret code", nil
}
func (oneFunctionStore) FunctionExists(ctx context.Context, functionID string) (bool, error) {
	return functionID == testID, nil
}

// recordSpans keeps finished spans in memory for one test.
func recordSpans(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	return exporter
}

// tracedServer runs the real routes and runner with a shell script as the runtime.
func tracedServer(t *testing.T, script string, slots int, timeout time.Duration) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runtime.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	processRunner := runner.NewProcessRunner(runner.ProcessRunnerConfig{
		BinaryPath: path, MaxConcurrent: slots, DefaultTimeout: timeout,
	})
	redisClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	wsHandler := ws.NewHandler(redisClient, nil, true)
	handler := api.NewHandler(oneFunctionStore{}, processRunner)
	server := httptest.NewServer(newRouter(handler, wsHandler, testToken, 10*time.Second))
	t.Cleanup(func() {
		server.Close()
		redisClient.Close()
	})
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

func execute(t *testing.T, url string) (int, []byte) {
	t.Helper()
	return post(t, url, "/execute/"+testID, "Bearer "+testToken, "{}")
}

// waitForServerSpan returns the server span with the given outcome and its children by name.
// The span ends just after the response is sent, so it may not be there yet.
func waitForServerSpan(t *testing.T, exporter *tracetest.InMemoryExporter, outcome string) (tracetest.SpanStub, map[string]tracetest.SpanStub) {
	t.Helper()
	for i := 0; i < 200; i++ {
		spans := exporter.GetSpans()
		for _, server := range spans {
			if server.SpanKind != trace.SpanKindServer || attributeOf(server, "vortex.outcome") != outcome {
				continue
			}
			children := map[string]tracetest.SpanStub{}
			for _, span := range spans {
				if span.Parent.SpanID() == server.SpanContext.SpanID() {
					children[span.Name] = span
				}
			}
			return server, children
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no server span with outcome %q in %v", outcome, exporter.GetSpans())
	return tracetest.SpanStub{}, nil
}

func attributeOf(span tracetest.SpanStub, key string) string {
	for _, attribute := range span.Attributes {
		if string(attribute.Key) == key {
			return attribute.Value.Emit()
		}
	}
	return ""
}

// checkNoSecrets fails if a span holds code, output, logs, errors, a token or a ticket.
func checkNoSecrets(t *testing.T, exporter *tracetest.InMemoryExporter, secrets ...string) {
	t.Helper()
	for _, span := range exporter.GetSpans() {
		text := fmt.Sprintf("%+v", span)
		for _, secret := range append(secrets, "secret", testToken) {
			if strings.Contains(text, secret) {
				t.Errorf("span %q contains %q: %s", span.Name, secret, text)
			}
		}
	}
}

func TestSpansOfACall(t *testing.T) {
	const logs = `"logs":[{"timestamp":"","level":"log","message":"secret log"}],"execution_time_ms":7`
	tests := []struct {
		name          string
		script        string
		status        int
		outcome       string
		time          string
		serverStatus  codes.Code
		processStatus codes.Code
	}{
		{"success", `echo '{"output":"secret output",` + logs + `}'`,
			http.StatusOK, "success", "7", codes.Unset, codes.Unset},
		{"script error", `echo '{"output":null,"error":"secret error",` + logs + `}'`,
			http.StatusUnprocessableEntity, "script_error", "7", codes.Unset, codes.Unset},
		{"timeout", `exec sleep 5`,
			http.StatusGatewayTimeout, "timeout", "", codes.Error, codes.Error},
		{"runtime error", `echo "secret stderr" >&2; exit 1`,
			http.StatusInternalServerError, "runtime_error", "", codes.Error, codes.Error},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exporter := recordSpans(t)
			url := tracedServer(t, tt.script, 1, 500*time.Millisecond)
			if status, body := execute(t, url); status != tt.status {
				t.Fatalf("status is %d, want %d: %s", status, tt.status, body)
			}

			server, children := waitForServerSpan(t, exporter, tt.outcome)
			if server.Name != "POST /execute/{functionID}" {
				t.Errorf("name is %q", server.Name)
			}
			want := map[string]string{
				"vortex.function_id":        testID,
				"vortex.execution_time_ms":  tt.time,
				"http.request.method":       "POST",
				"http.route":                "/execute/{functionID}",
				"http.response.status_code": fmt.Sprint(tt.status),
			}
			for key, value := range want {
				if got := attributeOf(server, key); got != value {
					t.Errorf("%s is %q, want %q", key, got, value)
				}
			}
			if server.Status.Code != tt.serverStatus {
				t.Errorf("server span status is %v, want %v", server.Status.Code, tt.serverStatus)
			}

			if len(children) != 3 {
				t.Errorf("there are %d child spans, want 3: %v", len(children), children)
			}
			for _, name := range []string{"load code", "get slot", "run process"} {
				if _, found := children[name]; !found {
					t.Errorf("span %q is missing", name)
				}
			}
			if children["run process"].Status.Code != tt.processStatus {
				t.Errorf("process span status is %v, want %v", children["run process"].Status.Code, tt.processStatus)
			}
			if len(exporter.GetSpans()) != 4 {
				t.Errorf("there are %d spans, want 4", len(exporter.GetSpans()))
			}
			checkNoSecrets(t, exporter)
		})
	}
}

func TestSpansAtFullCapacity(t *testing.T) {
	exporter := recordSpans(t)
	// Runs until the test creates the file
	release := filepath.Join(t.TempDir(), "release")
	url := tracedServer(t, `while [ ! -e "`+release+`" ]; do /bin/sleep 0.01; done
echo '{"output":1,"logs":[],"execution_time_ms":1}'`, 1, 10*time.Second)

	first := make(chan int)
	go func() {
		status, _ := execute(t, url)
		first <- status
	}()
	waitForActiveWorker(t, url)

	if status, body := execute(t, url); status != http.StatusServiceUnavailable {
		t.Errorf("status is %d, want 503: %s", status, body)
	}
	if err := os.WriteFile(release, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if status := <-first; status != http.StatusOK {
		t.Errorf("status of the first call is %d, want 200", status)
	}

	server, children := waitForServerSpan(t, exporter, "at_capacity")
	if server.Status.Code != codes.Error {
		t.Errorf("server span status is %v, want an error", server.Status.Code)
	}
	if children["get slot"].Status.Code != codes.Error {
		t.Errorf("slot span status is %v, want an error", children["get slot"].Status.Code)
	}
	if _, found := children["run process"]; found {
		t.Error("a rejected call has a process span")
	}
}

func waitForActiveWorker(t *testing.T, url string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		response, err := http.Get("http" + strings.TrimPrefix(url, "ws") + "/health")
		if err != nil {
			t.Fatal(err)
		}
		var health api.HealthResponse
		err = json.NewDecoder(response.Body).Decode(&health)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if health.ActiveWorkers == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the first call did not start")
}

func TestTheRuntimeGetsTheTraceID(t *testing.T) {
	const printArguments = `echo "{\"output\":\"$*\",\"logs\":[],\"execution_time_ms\":1}"`

	t.Run("on", func(t *testing.T) {
		exporter := recordSpans(t)
		_, body := execute(t, tracedServer(t, printArguments, 1, time.Second))
		server, _ := waitForServerSpan(t, exporter, "success")
		want := "--trace-id " + server.SpanContext.TraceID().String()
		if !strings.Contains(string(body), want) {
			t.Errorf("the arguments are %s, want %q", body, want)
		}
	})
	t.Run("off", func(t *testing.T) {
		_, body := execute(t, tracedServer(t, printArguments, 1, time.Second))
		if !strings.Contains(string(body), `"output":"-"`) {
			t.Errorf("the runtime got extra arguments: %s", body)
		}
	})
}

func TestSpansOfOtherRequests(t *testing.T) {
	exporter := recordSpans(t)
	url := tracedServer(t, "exit 1", 1, time.Second)

	// Health checks are not traced, so this must not add a span
	response, err := http.Get("http" + strings.TrimPrefix(url, "ws") + "/health")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("health status is %d, want 200", response.StatusCode)
	}

	// The caller controls the path, so it must not be recorded
	post(t, url, "/execute/secret-id", "Bearer "+testToken, "")
	post(t, url, "/deploy", "Bearer wrong-token", `{"code": "secret code"}`)
	_, body := post(t, url, "/ws-ticket/"+testID, "Bearer "+testToken, "")
	var ticket ws.TicketResponse
	if err := json.Unmarshal(body, &ticket); err != nil || ticket.Ticket == "" {
		t.Fatalf("there is no ticket in %s", body)
	}
	waitForServerSpan(t, exporter, "invalid_id")

	names := []string{}
	for _, span := range exporter.GetSpans() {
		names = append(names, span.Name)
	}
	want := "[POST /execute/{functionID} POST /deploy POST /ws-ticket/{functionID}]"
	if fmt.Sprint(names) != want {
		t.Errorf("spans are %v, want %s", names, want)
	}
	checkNoSecrets(t, exporter, ticket.Ticket, "wrong-token")
}
