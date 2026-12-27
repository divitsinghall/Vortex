// Package main is the entrypoint for the Vortex API server.
//
// This server orchestrates the Vortex FaaS platform by:
// - Accepting function deployments via POST /deploy
// - Executing functions via POST /execute/{id}
// - Managing function storage in MinIO (S3-compatible)
// - Invoking the Rust vortex-runtime binary for JavaScript execution
package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/redis/go-redis/v9"

	"github.com/vortex/vortex-api/internal/api"
	"github.com/vortex/vortex-api/internal/runner"
	"github.com/vortex/vortex-api/internal/store"
	"github.com/vortex/vortex-api/internal/tracing"
	"github.com/vortex/vortex-api/internal/ws"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	log.Println("Starting Vortex API Server...")

	// Configuration (could be loaded from env vars in production)
	redisAddr := getEnv("REDIS_ADDR", "localhost:6379")
	redisURL := "redis://" + redisAddr

	cfg := Config{
		// Local only, because the token is optional
		ServerAddr:     getEnv("VORTEX_LISTEN_ADDR", "127.0.0.1:8080"),
		RedisAddr:      redisAddr,
		APIToken:       os.Getenv("VORTEX_API_TOKEN"),
		AllowedOrigins: splitList(getEnv("VORTEX_ALLOWED_ORIGINS", "http://localhost:3000,http://127.0.0.1:3000")),
		MinIO: store.BlobStoreConfig{
			Endpoint:        getEnv("MINIO_ENDPOINT", "localhost:9000"),
			AccessKeyID:     getEnv("MINIO_ACCESS_KEY", "minioadmin"),
			SecretAccessKey: getEnv("MINIO_SECRET_KEY", "minioadmin"),
			BucketName:      getEnv("MINIO_BUCKET", "vortex-functions"),
			UseSSL:          false,
		},
		Runner: runner.ProcessRunnerConfig{
			BinaryPath:     getRuntimePath(),
			MaxConcurrent:  10,
			DefaultTimeout: 5 * time.Second,
			RedisURL:       redisURL, // Pass Redis URL to runner for Rust binary
		},
	}

	// Create context that listens for shutdown signals
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// The API works without tracing, so an error here does not stop it
	tracingOn, stopTracing, err := tracing.Setup(ctx)
	if err != nil {
		log.Printf("Warning: tracing is off: %v", err)
	}
	if tracingOn {
		log.Println("Tracing: on")
	}

	// Initialize storage layer (with retry logic for MinIO startup)
	log.Println("Connecting to MinIO...")
	blobStore, err := store.NewBlobStore(ctx, cfg.MinIO)
	if err != nil {
		log.Fatalf("Failed to initialize blob store: %v", err)
	}
	log.Println("Connected to MinIO successfully")

	// Initialize execution engine
	log.Printf("Initializing runner with max %d concurrent workers", cfg.Runner.MaxConcurrent)
	processRunner := runner.NewProcessRunner(cfg.Runner)

	// Initialize API handlers
	handler := api.NewHandler(blobStore, processRunner)

	// Initialize Redis client for WebSocket log streaming
	log.Printf("Connecting to Redis at %s...", cfg.RedisAddr)
	redisClient := redis.NewClient(&redis.Options{
		Addr: cfg.RedisAddr,
	})
	// Test Redis connection
	if _, err := redisClient.Ping(ctx).Result(); err != nil {
		log.Printf("Warning: Redis connection failed (log streaming disabled): %v", err)
	} else {
		log.Println("Connected to Redis successfully")
	}

	// Initialize WebSocket handler for real-time log streaming
	requireTicket := cfg.APIToken != ""
	wsHandler := ws.NewHandler(redisClient, cfg.AllowedOrigins, requireTicket)
	if requireTicket {
		log.Println("API token: required")
	} else {
		log.Println("API token: not set, so requests are not checked")
	}

	r := newRouter(handler, wsHandler, cfg.APIToken, 30*time.Second)

	// Create HTTP server
	server := &http.Server{
		Addr:         cfg.ServerAddr,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Start server in goroutine
	go func() {
		log.Printf("Server listening on %s", cfg.ServerAddr)
		log.Println("Endpoints:")
		log.Println("  POST /deploy          - Deploy a new function")
		log.Println("  POST /execute/{id}    - Execute a function")
		log.Println("  GET  /health          - Health check")
		log.Println("  POST /ws-ticket/{id}  - Get a ticket for the log stream")
		log.Println("  GET  /ws/{id}         - WebSocket log stream")

		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server failed: %v", err)
		}
	}()

	// Wait for shutdown signal
	sig := <-sigChan
	log.Printf("Received signal %v, shutting down gracefully...", sig)

	// Create shutdown context with timeout
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()

	// Attempt graceful shutdown
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("Server forced to shutdown: %v", err)
	}

	// A short limit, because the collector may be missing and Docker may soon stop the process
	tracingCtx, tracingCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer tracingCancel()
	if err := stopTracing(tracingCtx); err != nil {
		log.Printf("Some traces were not sent: %v", err)
	}

	log.Println("Server stopped")
}

// newRouter connects the routes and middleware.
func newRouter(handler *api.Handler, wsHandler *ws.Handler, apiToken string, restTimeout time.Duration) http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(requestLogger(os.Stdout)) // Logs all requests
	r.Use(middleware.Recoverer)     // Recovers from panics

	// Only the REST routes, because a log stream stays open for as long as the client wants
	r.Group(func(r chi.Router) {
		r.Use(tracing.Middleware)
		r.Use(middleware.Timeout(restTimeout))
		// No token, because the container health check calls it
		r.Get("/health", handler.HandleHealth)

		r.Group(func(r chi.Router) {
			r.Use(api.RequireToken(apiToken))
			handler.RegisterRoutes(r)
			wsHandler.RegisterTicketRoute(r)
		})
	})
	wsHandler.RegisterRoutes(r)
	return r
}

// requestLogger logs each request without its query, because the query can hold a ticket.
func requestLogger(out io.Writer) func(http.Handler) http.Handler {
	return middleware.RequestLogger(pathFormatter{
		&middleware.DefaultLogFormatter{Logger: log.New(out, "", log.LstdFlags)},
	})
}

type pathFormatter struct {
	middleware.LogFormatter
}

func (f pathFormatter) NewLogEntry(r *http.Request) middleware.LogEntry {
	// WithContext makes a copy, so the real request keeps its query
	logged := r.WithContext(r.Context())
	logged.RequestURI = r.URL.EscapedPath()
	return f.LogFormatter.NewLogEntry(logged)
}

// Config holds all configuration for the server.
type Config struct {
	ServerAddr     string
	RedisAddr      string   // Redis address for pub/sub log streaming
	APIToken       string   // empty when the API needs no token
	AllowedOrigins []string // websites that may open a log stream
	MinIO          store.BlobStoreConfig
	Runner         runner.ProcessRunnerConfig
}

// getEnv returns an environment variable or a default value.
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// splitList splits a comma-separated value and ignores spaces around the items.
func splitList(value string) []string {
	var items []string
	for _, item := range strings.Split(value, ",") {
		items = append(items, strings.TrimSpace(item))
	}
	return items
}

// getRuntimePath finds the vortex-runtime binary.
// It looks in several locations:
// 1. VORTEX_RUNTIME_PATH environment variable
// 2. ../vortex-runtime/target/debug/vortex-runtime (development)
// 3. ../vortex-runtime/target/release/vortex-runtime (release)
// 4. ./vortex-runtime (current directory)
func getRuntimePath() string {
	// Check environment variable first
	if path := os.Getenv("VORTEX_RUNTIME_PATH"); path != "" {
		return path
	}

	// Get the directory of the current executable
	execPath, err := os.Executable()
	if err != nil {
		log.Printf("Warning: could not determine executable path: %v", err)
		return "./vortex-runtime"
	}
	execDir := filepath.Dir(execPath)

	// Check common development paths
	candidates := []string{
		filepath.Join(execDir, "..", "vortex-runtime", "target", "debug", "vortex-runtime"),
		filepath.Join(execDir, "..", "vortex-runtime", "target", "release", "vortex-runtime"),
		filepath.Join(execDir, "vortex-runtime"),
		"../vortex-runtime/target/debug/vortex-runtime",
		"../vortex-runtime/target/release/vortex-runtime",
		"./vortex-runtime",
	}

	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			absPath, _ := filepath.Abs(candidate)
			log.Printf("Found vortex-runtime at: %s", absPath)
			return candidate
		}
	}

	// Default to current directory
	log.Println("Warning: vortex-runtime not found, using default path ./vortex-runtime")
	return "./vortex-runtime"
}
