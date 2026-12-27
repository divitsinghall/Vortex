# Vortex

[![CI](https://github.com/divitsinghall/Vortex/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/divitsinghall/Vortex/actions/workflows/ci.yml)

Vortex stores JavaScript functions and runs them when you call them over HTTP. Each call runs in its own process with its own V8 isolate, and its console output appears live in a dashboard.

![The dashboard after running a function](docs/dashboard.png)

## Quick start

You need Docker. The first build takes several minutes.

```bash
git clone https://github.com/divitsinghall/Vortex.git
cd Vortex
docker compose up --build -d
```

Open http://localhost:3000 and click Run. If your machine already runs Redis on port 6379, start with `REDIS_PORT=6380 docker compose up --build -d`.

To use the command line instead, you need Go 1.21 or newer, which downloads Go 1.27.5 by itself:

```bash
cd vortex-cli
go build -o vortex .
./vortex init                # writes a sample index.js
./vortex deploy index.js     # prints a function ID
./vortex run <function_id>
```

Or call the API directly:

```bash
curl -X POST http://localhost:8080/deploy \
  -H "Content-Type: application/json" \
  -d '{"code": "console.log(\"hi\"); return 1 + 2;"}'
curl -X POST http://localhost:8080/execute/<function_id>
```

`docker compose down` stops everything. Add `-v` to also delete the stored functions.

## How it works

```mermaid
flowchart LR
    CLI[CLI, Go] --> API
    Browser --> Web[Dashboard server, Next.js]
    Web --> API[API, Go]
    API -->|code| MinIO[(MinIO)]
    API -->|starts one per call| Runtime[Runtime, Rust and V8]
    Runtime -->|log lines| Redis[(Redis Pub/Sub)]
    Redis --> API
    API -->|WebSocket| Browser
```

One call to `POST /execute/{id}`:

1. The API checks the token, if one is set, and the form of the function ID.
2. It loads the code from MinIO. An unknown function gets a 404.
3. It takes one of 10 slots. If all are in use, the caller gets a 503 at once.
4. It starts `vortex-runtime`, sends the code over stdin, and passes no environment variables.
5. The runtime loads a V8 snapshot that already contains `console` and the timers, then runs the code inside an async function, so `await` and `return` work at the top level.
6. Each console line goes to Redis, and the API forwards it to the browsers that are listening.
7. The runtime prints the result and all logs as JSON and exits. The API returns them to the caller.

## Limits

| What | Limit | What the caller sees |
|---|---|---|
| Time per call, including process start | 5 s | 504 |
| Calls at once | 10 | 503 |
| V8 heap per call | 128 MB | 422, `memory limit exceeded` |
| Logs per call | 1 MB | later lines are dropped, and one line says so |
| Result and logs as JSON | 10 MB | 422 |
| Deploy request | 1 MB | 413 |
| Memory of the backend container | 2 GB | the script is stopped and the call gets a 500 |
| Processes and threads in the backend container | 256 | |

Typed arrays are stored outside the V8 heap, so only the container limit stops a script that fills them. The runtime marks itself as the first process for Linux to stop, so the API keeps running. The end-to-end test checks this with 10 such scripts at once.

## Security model

- **Not for untrusted public use.** Scripts have no file, network or process functions. But the runtimes share one container and one user with the API, so a bug in V8 could expose the API, the stored code and the credentials.
- **The API token is optional.** Set `VORTEX_API_TOKEN` before `docker compose up`, and in the shell where you use the CLI. There is one token for everyone and no user accounts.
- **The dashboard has no login.** Its server adds the token to its calls, so the browser never gets it. Anyone who can open the dashboard can run code.
- **Every published port is bound to 127.0.0.1**, because of the two points above, and because MinIO uses its default password and Redis has none.
- **Live logs need a ticket when a token is set.** A browser cannot send a token with a WebSocket. A ticket works once, for one function, for 30 seconds. Tickets are kept in memory, so this works with one API server only.

## Benchmarks

One laptop (Apple M5 Pro) with Docker, not production traffic. "Original" is the code before the reliability fixes. "Current" is commit `01d1ebf`, which is older than the Go 1.27 update, the container limits and tracing.

| | Original | Current |
|---|---:|---:|
| Runtime process, start to exit, p50 | 3.69 ms | 1.70 ms |
| Failed calls, 10 at a time to one function | 39.88% | 0.00% |
| Live log lines delivered | 10.07% | 100.00% |
| Successful calls per second, 10 clients | 821.43 | 1,212.08 |
| Successful calls per second, 100 clients | 757.02 | 1,137.55 |
| Calls rejected with 503, 100 clients | 52.88% | 42.65% |

Every function in the load test is `return 1`, so this measures the cost of a call and not of real work. One change made things slower: V8 loop unrolling is off, because it can stop the heap limit from ending an endless loop. A script made of small loops takes 26% longer.

The method, all results and the raw data are in [bench/README.md](bench/README.md).

## Tracing

Tracing uses OpenTelemetry and is off by default. This starts it with [Jaeger](https://www.jaegertracing.io/) at http://localhost:16686:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://jaeger:4318 docker compose --profile tracing up --build -d
```

To stop Jaeger as well, use `docker compose --profile tracing down`.

![One call in Jaeger](docs/trace.png)

This is one call of `return 1`. Most of the 2.6 ms is the runtime process: starting it, loading V8 and exiting. Loading the code from MinIO takes 0.4 ms, and getting a slot takes almost nothing, because a call never waits for one.

Spans hold the function ID, the outcome, the status and times. They never hold code, output, log text, tokens or tickets. When tracing is on, each log line has the trace ID. Health checks are not traced.

## Decisions

### One process per call

A crash or a memory leak ends with its process, and calls share no memory. Many isolates in one process would start faster, but only V8 would separate them.

### No pool of warm processes

For a function as small as `return 1`, the process is most of the call: 83% of the 2.6 ms in the trace above. A pool of processes that are already started could save about 2 ms per call.

But calls must not share a process, so every call would still need its own new one. The pool would only start it earlier. The CPU work stays the same, so when the CPU is busy, a pool would not allow more calls per second. The API would also have to refill the pool, replace processes that die while idle, stop them all on shutdown, and keep their memory in use between calls.

I chose the simpler code over the 2 ms. For a function that does 50 ms of work, a pool would save about 4%.

I would build it if a load test with realistic functions showed that process start is more than 20% of the p50 time of a call, or if the start itself grew past 10 ms, for example because the runtime has more to load.

### What I would change for real users

- Run each call in a sandbox such as gVisor or Firecracker, away from the API and its credentials.
- Add user accounts, with a limit on calls and memory for each user.
- Move tickets to Redis, so that several API servers can run. Put calls in a short queue instead of answering 503 at once.
- Use a managed object store and a Redis with a password, over TLS.
- Trace only a share of the calls, and add metrics and alerts.

## Known limits

- **MinIO images.** The official MinIO images were withdrawn, so this uses a community fork, `pgsty/minio`, for local development. The fork continues under the name `pgsty/silo`, so this image gets no more updates.
- Functions cannot be listed, changed or deleted through the API.
- Scripts have standard JavaScript, `console` and timers, but no `fetch`, `require` or `import` of packages.
- A log line can be missing from the live view if the function logs it before the browser is connected. The response always has every line up to the log limit.
- One very large allocation, such as `new Array(5e7).fill(1)`, can make V8 end the process. The caller then gets a 500.
- Ten calls at once that each return a list of millions of numbers can use up the 2 GB, and some of them then get a 500.
- In script errors, column numbers on line 1 are 14 too high.
- The dashboard loads its editor from a CDN, so it needs internet access.
- For the packages that the dashboard uses at runtime, `npm audit --omit=dev` reports `dompurify` (high) and `monaco-editor` (moderate). The newest stable Monaco, 0.58.0, contains that DOMPurify version, but both warnings need its `SAFE_FOR_TEMPLATES` option, which Monaco does not use.

## Tests

You need Go 1.21 or newer, Rust 1.88 or newer, and Node 22 or newer. Run these from the root of the repo:

```bash
(cd vortex-api && go vet ./... && go test -race ./...)
(cd vortex-cli && go vet ./... && go test -race ./...)
(cd vortex-runtime && cargo test --locked)
(cd vortex-web && npm ci && npm run lint && npm test && npm run build)
```

With the stack running, this deploys and runs functions through the API and the dashboard, and checks live logs and the memory limit. It also needs `curl` and `jq`:

```bash
./scripts/e2e.sh
```

This test needs a Redis server:

```bash
(cd vortex-runtime && REDIS_URL=redis://127.0.0.1:6379 cargo test --locked --test log_delivery -- --ignored)
```

CI runs all of them on every pull request.

## License

[MIT](LICENSE)
