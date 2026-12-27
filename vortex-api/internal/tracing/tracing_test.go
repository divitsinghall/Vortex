package tracing

import (
	"context"
	"net"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestTracingIsOffByDefault(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	enabled, shutdown, err := Setup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Error("tracing is on without an address")
	}
	ctx, span := Start(context.Background(), "test")
	span.End()
	if TraceID(ctx) != "" {
		t.Errorf("trace ID is %q, want none", TraceID(ctx))
	}
	if err := shutdown(context.Background()); err != nil {
		t.Error(err)
	}
}

func TestACollectorThatNeverAnswersHoldsNothingUp(t *testing.T) {
	// Accepts connections in the kernel, but nothing reads from them
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://"+listener.Addr().String())

	enabled, shutdown, err := Setup(context.Background())
	if err != nil || !enabled {
		t.Fatalf("tracing did not start: %v", err)
	}
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })

	// More spans than the queue holds, so the later ones are dropped
	start := time.Now()
	for i := 0; i < 10000; i++ {
		_, span := Start(context.Background(), "test")
		span.End()
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("10,000 spans took %v", elapsed)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start = time.Now()
	if err := shutdown(ctx); err == nil {
		t.Error("shutdown reported that the spans were sent")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("shutdown took %v", elapsed)
	}
}
