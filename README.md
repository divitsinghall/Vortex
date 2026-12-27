<div align="center">

# ⚡ Vortex

### A Serverless JavaScript Runner Built with Go, Rust and V8

[![Rust](https://img.shields.io/badge/Rust-000000?style=flat-square&logo=rust&logoColor=white)](https://www.rust-lang.org/)
[![Go](https://img.shields.io/badge/Go-00ADD8?style=flat-square&logo=go&logoColor=white)](https://golang.org/)
[![V8](https://img.shields.io/badge/V8-4285F4?style=flat-square&logo=v8&logoColor=white)](https://v8.dev/)
[![Docker](https://img.shields.io/badge/Docker-2496ED?style=flat-square&logo=docker&logoColor=white)](https://www.docker.com/)
[![Redis](https://img.shields.io/badge/Redis-DC382D?style=flat-square&logo=redis&logoColor=white)](https://redis.io/)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg?style=flat-square)](LICENSE)

Vortex stores JavaScript functions and runs them on demand. Each call runs in its own operating system process with its own V8 isolate, embedded in a Rust program.

[Quick Start](#-quick-start) • [Architecture](#-architecture) • [Features](#-key-features) • [Documentation](#-usage-guide) • [Engineering](#-engineering-decisions)

</div>

---

## 🎯 What is Vortex?

Vortex is a complete serverless platform inspired by Cloudflare Workers and AWS Lambda@Edge, built from scratch to demonstrate:

- **Process per Call**: Each call starts a new process with its own V8 isolate, so calls share no memory
- **Go Control Plane**: HTTP API orchestration with concurrent worker pools
- **Real-Time Observability**: Redis Pub/Sub log streaming via WebSocket
- **Unified Deployment**: Multi-stage Docker builds packaging Rust and Go binaries

```
User Code → Go API → MinIO Storage → Rust V8 Runtime → JSON Response
                  ↓
            Redis Pub/Sub → WebSocket → Real-Time Dashboard
```

---

## 📐 Architecture

```mermaid
flowchart TB
    subgraph Client["Client Layer"]
        CLI["vortex-cli<br/>(Go + Cobra)"]
        Web["vortex-web<br/>(Next.js Dashboard)"]
    end

    subgraph ControlPlane["Control Plane"]
        API["vortex-api<br/>(Go + Chi Router)"]
        WS["WebSocket Handler"]
    end

    subgraph Storage["Storage Layer"]
        MinIO["MinIO<br/>(S3-Compatible)"]
        Redis["Redis<br/>(Pub/Sub)"]
    end

    subgraph Runtime["Execution Layer"]
        Runner["Process Runner<br/>(os/exec)"]
        V8["vortex-runtime<br/>(Rust + V8 Isolates)"]
    end

    CLI --> |HTTP POST /deploy| API
    CLI --> |HTTP POST /execute| API
    Web --> |REST API| API
    Web --> |WebSocket /ws| WS

    API --> |Store Code| MinIO
    API --> |Spawn Process| Runner
    Runner --> |Execute| V8
    V8 --> |Publish Logs| Redis
    WS --> |Subscribe| Redis
    
    V8 --> |JSON Result| Runner
    Runner --> |Response| API
```

---

## ✨ Key Features

### ⚡ V8 Startup Snapshot

`build.rs` runs `bootstrap.js` once at build time and saves the V8 heap to a file. Each new process loads that file instead of running the setup code again:

```rust
let runtime = JsRuntime::new(RuntimeOptions {
    startup_snapshot: Some(STARTUP_SNAPSHOT),
    ..Default::default()
});
```

### 🔒 Sandboxing

Each function executes in an isolated V8 context via `deno_core`. Memory is completely separated between invocations:

- No shared state between functions
- No filesystem access (unless explicitly granted)
- No network access (controlled via ops)
- Fixed time limit of 5 seconds per call, including time spent waiting

The runtime also limits what one call can use:

| Limit | Default | Flag |
|-------|---------|------|
| V8 heap | 128 MB | `--max-heap-mb` |
| Total log size | 1 MB | `--max-log-bytes` |

A script that reaches the heap limit fails with `memory limit exceeded`. V8 needs some spare memory to stop the script, so the heap can briefly grow to twice the limit. One very large allocation, such as `new Array(5e7).fill(1)`, can still make V8 abort the process.

The buffers behind typed arrays (`Uint8Array` and similar) are stored outside the V8 heap, so the heap limit does not count them. Set a memory limit on the container as well.

Known limit: in script errors, column numbers on line 1 are 14 too high, because the runtime places the code inside an async function. Line numbers and all other columns are correct.

### 🌊 Real-Time Observability

Console output streams to your terminal in real-time via Redis Pub/Sub:

```
┌─────────────┐    ┌─────────────┐    ┌─────────────┐
│  V8 Runtime │───▶│    Redis    │───▶│  WebSocket  │
│ console.log │    │   Pub/Sub   │    │   Client    │
└─────────────┘    └─────────────┘    └─────────────┘
```

### 🚀 Unified Deployment

A single Docker image contains both the Go API and Rust runtime, enabling `os/exec` subprocess communication:

```dockerfile
# Multi-stage build: Rust + Go → debian-slim
FROM rust:1.88.0-bookworm AS rust-builder
FROM golang:1.27.5-bookworm AS go-builder
FROM debian:bookworm-slim AS runtime
COPY --from=rust-builder /vortex-runtime /usr/local/bin/
COPY --from=go-builder /vortex-api /usr/local/bin/
```

### ⏱️ Async Concurrency

The `op_sleep` Tokio integration prevents `setTimeout`/`setInterval` from blocking the event loop:

```javascript
// This doesn't block the V8 thread
await new Promise(resolve => setTimeout(resolve, 1000));
console.log("Non-blocking timer!");
```

---

## 🚀 Quick Start

### Prerequisites

- [Docker](https://www.docker.com/) & [Docker Compose](https://docs.docker.com/compose/)
- [Go 1.27+](https://golang.org/) (for CLI)
- [Node.js 26](https://nodejs.org/) (for dashboard development without Docker)

### One-Command Deployment

```bash
# Clone the repository
git clone https://github.com/divitsinghall/Vortex.git
cd Vortex

# Start the entire platform
docker compose up --build

# Services:
#   - API:      http://localhost:8080
#   - Frontend: http://localhost:3000
#   - MinIO:    http://localhost:9001
```

### Install the CLI

```bash
cd vortex-cli
go build -o vortex .

# Add to PATH (optional)
sudo mv vortex /usr/local/bin/
# Or create an alias
alias vortex="$(pwd)/vortex"
```

---

## 📖 Usage Guide

### 1. Initialize a Function

```bash
$ vortex init

 __     __         _            
 \ \   / /__  _ __| |_ _____  __
  \ \ / / _ \| '__| __/ _ \ \/ /
   \ V / (_) | |  | ||  __/>  < 
    \_/ \___/|_|   \__\___/_/\_\

→ Initializing new Vortex function...
✓ Created index.js
→ Next steps:
  1. Edit index.js to add your logic
  2. Deploy with: vortex deploy index.js
```

### 2. Write Your Function

```javascript
// index.js
console.log("🚀 Function starting...");

// Top-level await works
await new Promise(resolve => setTimeout(resolve, 100));

// Perform computation
const result = {
    message: "Hello from Vortex!",
    timestamp: new Date().toISOString(),
    computed: Array.from({ length: 5 }, (_, i) => i * i),
};

console.log("Result:", JSON.stringify(result, null, 2));

// Return data to the caller
return result;
```

### 3. Deploy

```bash
$ vortex deploy index.js

→ Deploying index.js (342 bytes)...
✓ Function deployed successfully!

Function ID: a1b2c3d4-e5f6-7890-abcd-ef1234567890

Run your function with:
  vortex run a1b2c3d4-e5f6-7890-abcd-ef1234567890
```

### 4. Execute

```bash
$ vortex run a1b2c3d4-e5f6-7890-abcd-ef1234567890

→ Executing function a1b2c3d4-e5f6-7890-abcd-ef1234567890...

📋 Console Output:

  [log] 🚀 Function starting...
  [log] Result: {
    "message": "Hello from Vortex!",
    "timestamp": "2024-12-15T17:30:00.000Z",
    "computed": [0, 1, 4, 9, 16]
  }

📦 Return Value:

  {
    "message": "Hello from Vortex!",
    "timestamp": "2024-12-15T17:30:00.000Z",
    "computed": [0, 1, 4, 9, 16]
  }

⏱  Executed in 142ms
```

---

## 🔬 Engineering Decisions

### Why One Process per Call?

Each call runs in its own process with its own V8 isolate. A crash or a memory leak ends with that process, and calls share no memory. The cost is that every call has to start a process. Many isolates in one process would start faster, but they would be separated only by V8.

All calls run inside the one backend container, so they share its file system, network and memory limit.

### Snapshot and Base Image

The snapshot contains only the JavaScript setup code. The runtime connects to Redis after the snapshot loads. The backend image uses Debian and not Alpine, because the V8 library needs glibc.

## Decisions

### No pool of warm processes

Starting a process, running `return 1` and exiting takes about 1.7 ms (p50, see [bench](bench/README.md)). A pool of processes that are already started could save at most that much per call. In return, the API would have to refill the pool, replace processes that die while idle, stop them all on shutdown, and keep their memory in use between calls. That is a lot of code for less than 2 ms.

For a function as small as `return 1`, the process is most of the call, so a pool would raise the calls per second in the load test. For a function that does 50 ms of work, it would save about 3%.

I would build it if a load test with realistic functions showed that process start is more than 20% of the p50 time of a call, or if the start itself grew past 10 ms, for example because the runtime has more to load.

---

## 📊 Benchmarks

Measured on one laptop (Apple M5 Pro) with Docker, not with production traffic. "Original" is the code before the reliability fixes.

| | Original | Current |
|---|---:|---:|
| Cold start, p50 | 3.69 ms | 1.70 ms |
| Failed calls, 10 at a time to one function | 39.88% | 0.00% |
| Live log lines delivered | 10.07% | 100.00% |
| Successful calls per second, 10 clients | 821.43 | 1,212.08 |
| Successful calls per second, 100 clients | 757.02 | 1,137.55 |
| Calls rejected with 503, 100 clients | 52.88% | 42.65% |

- **Cold start** is the runtime process from start to exit for `return 1`, not a full API call. Loading the V8 snapshot lowers it by 44%, measured on the commits just before and after that change.
- **Load** uses the function `return 1`, with one function per client. The API has 10 slots and answers 503 when they are all in use. A client waits 100 ms after each 503.
- **A cost:** V8 loop unrolling is turned off, because it can stop the heap limit from ending an endless loop. A script made of small loops takes 26% longer, which is close to the worst case.

The method, all results, the limits and the raw data are in [bench](bench/README.md).

---

## 📁 Project Structure

```
Vortex/
├── vortex-runtime/          # Rust V8 Execution Engine
│   ├── src/
│   │   ├── main.rs          # CLI entrypoint
│   │   ├── worker.rs        # JsRuntime wrapper
│   │   ├── ops.rs           # Custom Deno ops (console, sleep)
│   │   └── bootstrap.js     # JavaScript polyfills
│   ├── Cargo.toml
│   └── build.rs             # Snapshot generation
│
├── vortex-api/              # Go Control Plane
│   ├── cmd/server/main.go   # HTTP server entrypoint
│   └── internal/
│       ├── api/             # HTTP handlers
│       ├── runner/          # Process execution pool
│       ├── store/           # MinIO integration
│       └── ws/              # WebSocket handler
│
├── vortex-cli/              # Go Command-Line Tool
│   ├── main.go
│   └── cmd/
│       ├── root.go          # Base command + config
│       ├── init.go          # vortex init
│       ├── deploy.go        # vortex deploy
│       └── run.go           # vortex run
│
├── vortex-web/              # Next.js Dashboard
│   └── src/
│       ├── app/             # App Router pages
│       └── components/      # React components
│
├── bench/                   # Benchmark scripts and results
├── Dockerfile.backend       # Multi-stage Rust + Go build
├── docker-compose.yml       # Full stack orchestration
└── README.md
```

---

## 🛠️ Development

### Local Development (Without Docker)

```bash
# Terminal 1: Start MinIO and Redis from the repo root
docker compose up minio redis

# Terminal 2: Build Rust runtime
cd vortex-runtime
cargo build --release

# Terminal 3: Run Go API
cd vortex-api
go run cmd/server/main.go

# Terminal 4: Run frontend
cd vortex-web
npm ci
npm run dev
```

### Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `REDIS_ADDR` | `localhost:6379` | Redis connection address |
| `MINIO_ENDPOINT` | `localhost:9000` | MinIO S3 endpoint |
| `MINIO_ACCESS_KEY` | `minioadmin` | MinIO access key |
| `MINIO_SECRET_KEY` | `minioadmin` | MinIO secret key |
| `VORTEX_RUNTIME_PATH` | Auto-detected | Path to Rust binary |
| `VORTEX_LISTEN_ADDR` | `127.0.0.1:8080` | Address the API listens on. The Docker image sets `0.0.0.0:8080` |
| `VORTEX_ALLOWED_ORIGINS` | `http://localhost:3000,http://127.0.0.1:3000` | Addresses of the dashboard, separated by commas. Read by the API and the dashboard server |
| `VORTEX_API_TOKEN` | not set | Token that the API requires. Read by the API, the dashboard server and the CLI |
| `VORTEX_API_URL` | `http://localhost:8080` | API address that the dashboard server uses |

### API Token

Set `VORTEX_API_TOKEN` to protect the API. Without it, requests are not checked.

```bash
export VORTEX_API_TOKEN="$(openssl rand -hex 32)"
docker compose up --build
vortex deploy index.js   # the CLI reads the same variable
```

The dashboard server adds the token to its calls, so the browser never receives it. The dashboard has no login, so anyone who can open it can run code through it. For this reason, Docker Compose publishes the dashboard and the API on `127.0.0.1` only.

Log stream tickets are kept in memory, so this works with one API server only.

---

## 📚 API Reference

When `VORTEX_API_TOKEN` is set, every `POST` request needs the header `Authorization: Bearer <token>`. Otherwise the status is `401`.

### `POST /deploy`

Deploy a new function.

```bash
curl -X POST http://localhost:8080/deploy \
  -H "Content-Type: application/json" \
  -d '{"code": "return {hello: \"world\"};"}'
```

**Response:**
```json
{
  "function_id": "a1b2c3d4-e5f6-7890-abcd-ef1234567890"
}
```

Errors: `400` invalid JSON or empty code, `413` body larger than 1 MB.

### `POST /execute/{function_id}`

Execute a deployed function.

```bash
curl -X POST http://localhost:8080/execute/a1b2c3d4-e5f6-7890-abcd-ef1234567890
```

**Response:**
```json
{
  "output": { "hello": "world" },
  "logs": [
    { "level": "log", "message": "Hello!", "timestamp": "..." }
  ],
  "execution_time_ms": 42
}
```

If the function throws, the status is `422` and the response has the error and the logs so far:

```json
{
  "error": "Unprocessable Entity",
  "message": "Error: boom\n    at [vortex:user_script]:2:7",
  "logs": [
    { "level": "log", "message": "Hello!", "timestamp": "..." }
  ],
  "execution_time_ms": 3
}
```

Other errors: `400` invalid function ID, `404` unknown function, `422` too much output, `503` all workers busy, `504` timeout.

### `GET /health`

Health check endpoint.

```bash
curl http://localhost:8080/health
```

**Response:**
```json
{
  "status": "healthy",
  "active_workers": 2,
  "max_workers": 10
}
```

### `WebSocket /ws/{function_id}`

Real-time log streaming during execution.

When `VORTEX_API_TOKEN` is set, first call `POST /ws-ticket/{function_id}`. It returns `{"ticket": "..."}`. Add the ticket to the address as `?ticket=...`. It works once, for that function, for 30 seconds.

```javascript
const ws = new WebSocket('ws://localhost:8080/ws/a1b2c3d4-...');
ws.onmessage = (event) => {
  const log = JSON.parse(event.data);
  console.log(`[${log.level}] ${log.message}`);
};
```

---

## 🗺️ Roadmap

- [ ] **Cron Triggers**: Scheduled function execution
- [ ] **KV Storage**: Durable key-value store per function
- [ ] **Metrics Dashboard**: Prometheus + Grafana integration
- [ ] **TypeScript Support**: Direct `.ts` file execution
- [ ] **WASM Modules**: WebAssembly function support

---

## 📄 License

MIT License. See [LICENSE](LICENSE) for details.

---

<div align="center">

**Built with ❤️ using Rust, Go, and V8**

[Report Bug](https://github.com/divitsinghall/Vortex/issues) • [Request Feature](https://github.com/divitsinghall/Vortex/issues)

</div>
