// Package tracing records one trace for each REST request, except /health, with OpenTelemetry.
//
// A span may hold the function ID, the outcome, the status and times. Never add code,
// output, log text, tokens, tickets or error messages, because these can hold user data.
package tracing

import (
	"context"
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const serviceName = "vortex-api"

// Setup turns tracing on if OTEL_EXPORTER_OTLP_ENDPOINT is set, and reports whether it did.
// The returned function sends the spans that are still waiting.
//
// Spans are sent in the background and dropped when too many wait, so a collector
// that is slow or missing cannot hold up a request.
func Setup(ctx context.Context) (enabled bool, shutdown func(context.Context) error, err error) {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return false, func(context.Context) error { return nil }, nil
	}

	// The exporter reads the address from the same variable. It does not connect yet.
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return false, func(context.Context) error { return nil }, err
	}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", serviceName))),
	)
	otel.SetTracerProvider(provider)
	return true, provider.Shutdown, nil
}

// Start begins a span. When tracing is off, the span does nothing.
func Start(ctx context.Context, name string, options ...trace.SpanStartOption) (context.Context, trace.Span) {
	return otel.Tracer(serviceName).Start(ctx, name, options...)
}

// TraceID returns the ID of the current trace, or an empty string when tracing is off.
func TraceID(ctx context.Context) string {
	spanContext := trace.SpanContextFromContext(ctx)
	if !spanContext.IsValid() {
		return ""
	}
	return spanContext.TraceID().String()
}

// SetFunctionID adds the function ID to the current span. Check the ID first, because
// an invalid one is text from the caller.
func SetFunctionID(ctx context.Context, functionID string) {
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("vortex.function_id", functionID))
}

// SetOutcome adds the result of a call to the current span. Use a fixed word, not an error message.
func SetOutcome(ctx context.Context, outcome string) {
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("vortex.outcome", outcome))
}

// SetExecutionTime adds the time that the runtime measured to the current span.
func SetExecutionTime(ctx context.Context, ms uint64) {
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int64("vortex.execution_time_ms", int64(ms)))
}

// Middleware records one server span for each request.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, span := Start(r.Context(), r.Method, trace.WithSpanKind(trace.SpanKindServer))
		// Not a plain defer span.End(), because that would record the message of a panic
		defer func() { span.End() }()

		response := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(response, r.WithContext(ctx))

		// The pattern of the route and not the path, which the caller can fill with any text
		route := chi.RouteContext(ctx).RoutePattern()
		span.SetName(r.Method + " " + route)
		span.SetAttributes(
			attribute.String("http.request.method", r.Method),
			attribute.String("http.route", route),
			attribute.Int("http.response.status_code", response.Status()),
		)
		if response.Status() >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, "")
		}
	})
}
