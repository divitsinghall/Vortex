// Package main starts the Vortex API server.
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
			RedisURL:       redisURL,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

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

	log.Println("Connecting to MinIO...")
	blobStore, err := store.NewBlobStore(ctx, cfg.MinIO)
	if err != nil {
		log.Fatalf("Failed to initialize blob store: %v", err)
	}
	log.Println("Connected to MinIO successfully")

	log.Printf("Initializing runner with max %d concurrent workers", cfg.Runner.MaxConcurrent)
	processRunner := runner.NewProcessRunner(cfg.Runner)

	handler := api.NewHandler(blobStore, processRunner)

	log.Printf("Connecting to Redis at %s...", cfg.RedisAddr)
	redisClient := redis.NewClient(&redis.Options{
		Addr: cfg.RedisAddr,
	})
	if _, err := redisClient.Ping(ctx).Result(); err != nil {
		log.Printf("Warning: Redis connection failed (log streaming disabled): %v", err)
	} else {
		log.Println("Connected to Redis successfully")
	}

	requireTicket := cfg.APIToken != ""
	wsHandler := ws.NewHandler(redisClient, cfg.AllowedOrigins, requireTicket)
	if requireTicket {
		log.Println("API token: required")
	} else {
		log.Println("API token: not set, so requests are not checked")
	}

	r := newRouter(handler, wsHandler, cfg.APIToken, 30*time.Second)

	server := &http.Server{
		Addr:         cfg.ServerAddr,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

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

	sig := <-sigChan
	log.Printf("Received signal %v, shutting down gracefully...", sig)

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()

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
	r.Use(requestLogger(os.Stdout))
	r.Use(middleware.Recoverer)

	// No token, because the container health check calls it. Not traced, because it is
	// called every few seconds and would hide the real calls.
	r.With(middleware.Timeout(restTimeout)).Get("/health", handler.HandleHealth)

	// Only the REST routes, because a log stream stays open for as long as the client wants
	r.Group(func(r chi.Router) {
		r.Use(tracing.Middleware)
		r.Use(middleware.Timeout(restTimeout))
		r.Use(api.RequireToken(apiToken))
		handler.RegisterRoutes(r)
		wsHandler.RegisterTicketRoute(r)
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

type Config struct {
	ServerAddr     string
	RedisAddr      string
	APIToken       string   // empty when the API needs no token
	AllowedOrigins []string // websites that may open a log stream
	MinIO          store.BlobStoreConfig
	Runner         runner.ProcessRunnerConfig
}

// getEnv treats an empty variable as not set.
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

// getRuntimePath looks in the build folders of this repo when VORTEX_RUNTIME_PATH is not set,
// so local development works without settings. A debug build is used before a release build.
func getRuntimePath() string {
	if path := os.Getenv("VORTEX_RUNTIME_PATH"); path != "" {
		return path
	}

	execPath, err := os.Executable()
	if err != nil {
		log.Printf("Warning: could not determine executable path: %v", err)
		return "./vortex-runtime"
	}
	execDir := filepath.Dir(execPath)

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

	log.Println("Warning: vortex-runtime not found, using default path ./vortex-runtime")
	return "./vortex-runtime"
}
