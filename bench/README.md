# Benchmarks

These numbers come from one laptop running Docker. They compare versions of Vortex with each other on that machine. They do not describe production traffic.

## Versions

| Name | Commit | What it is |
|---|---|---|
| original | `968940f` | `main` before the reliability fixes |
| before-snapshot | `e090c8b` | the commit just before the V8 snapshot is loaded |
| after-snapshot | `7e2c8b9` | the commit that loads the V8 snapshot |
| current | `01d1ebf` | `main` when the benchmarks were written |
| unrolling-on | `01d1ebf` | current without the flag that turns V8 loop unrolling off (`unrolling-on.patch`) |

Every version is built from its own Git worktree with the same `Dockerfile`: Linux arm64, release mode, Rust 1.88.0 and the same base images, pinned by digest. The original Dockerfile no longer builds, so this folder has its own.

## Machine

MacBook with an Apple M5 Pro (model Mac17,9) and 48 GiB of memory, macOS 27.2.1, on AC power. Docker Desktop 4.53.0 (engine 29.0.1) had 8 CPUs and 7.65 GiB of memory. The run was on 27 December 2026. Full commits, image digests and binary checksums are in `results/environment.txt`.

## Method

- Each experiment runs for 3 rounds. The order of the versions is reversed in even rounds.
- If a number that `summary.mjs` compares differs by more than 10% between rounds, the whole experiment gets 2 extra rounds. This rule was committed before the run. No round was dropped or replaced.
- Everything runs in a private Docker network with no published ports. In B, C and D, each measurement starts with a new API, MinIO and Redis.
- The raw data is in `results`, and `summary.mjs` calculates every result below from it. `summary.csv` has the result of each round.
- In B, C and D, the statuses that the client saw are compared with the API's own request log. All of them matched.
- Background processes on the Mac were checked before and after each round.

## Results

### A. Cold start

This is the time of the runtime process from start to exit, for the script `return 1`. It is not a full API call: it does not include HTTP, MinIO or Redis. A small Rust program (`timer.rs`) in the same container measures it. Each round has 20 warmup runs that are not counted and 300 counted runs per version.

| Version | Runs | p50 | p95 | p50 by round |
|---|---:|---:|---:|---|
| original | 1,500 | 3.69 ms | 3.94 ms | 3.68, 3.66, 3.70, 3.68, 3.72 |
| before-snapshot | 1,500 | 3.69 ms | 3.94 ms | 3.70, 3.68, 3.74, 3.67, 3.67 |
| after-snapshot | 1,500 | 2.07 ms | 2.35 ms | 2.04, 2.08, 2.09, 2.06, 2.11 |
| current | 1,500 | 1.70 ms | 1.92 ms | 1.67, 1.68, 1.71, 1.69, 1.75 |
| control (`/bin/echo`) | 1,500 | 0.16 ms | 0.19 ms | 0.15, 0.17, 0.15, 0.17, 0.15 |

The snapshot lowers p50 by 44% (before-snapshot to after-snapshot). Current is lower again, but the cause of that second drop was not measured. The control shows how long it takes to start any process.

### B. Parallel calls to one function

500 calls per round to one function, 10 at a time, through the API. The function is `return 1`.

| Version | Calls | Failed | Failure rate | 503 | Failure rate by round |
|---|---:|---:|---:|---:|---|
| original | 2,500 | 997 | 39.88% | 0 | 43.80, 38.40, 40.80, 42.60, 33.80 |
| current | 2,500 | 0 | 0.00% | 0 | 0 in every round |

In the original, parallel calls share one temp file. 100 of the 997 failed calls returned status 200 with an empty output, because they read the file while another call was writing it. The rest returned 500.

### C. Live log lines

A script prints 100 lines, 20 times per round. It starts after Redis confirms that the API is subscribed for the WebSocket client.

| Version | Lines printed | Lines delivered | Share | Share by round |
|---|---:|---:|---:|---|
| original | 10,000 | 1,007 | 10.07% | 10.70, 9.95, 9.20, 10.25, 10.25 |
| current | 10,000 | 10,000 | 100.00% | 100 in every round |

The missing lines were still in the response at the end of the call. Only the live stream lost them.

### D. Load

k6 runs 10, 50 and 100 clients for 60 seconds each. Every client calls its own function, because parallel calls to one function fail in the original (see B). Every function is `return 1`, so this measures the cost of a call and not of useful work. A client sends its next call as soon as it has an answer, but waits 100 ms after a 503.

The API has 10 slots, so it runs at most 10 functions at once. It answers 503 when all of them are in use.

| Clients | Version | Successful calls/s | p50 | p95 | 503 rate | Other errors | Successful calls/s by round |
|---:|---|---:|---:|---:|---:|---:|---|
| 10 | original | 821.43 | 11.6 ms | 18.6 ms | 0.00% | 0 | 829.70, 828.37, 806.22 |
| 10 | current | 1,212.08 | 7.9 ms | 12.6 ms | 0.00% | 0 | 1,223.80, 1,217.47, 1,194.98 |
| 50 | original | 798.49 | 12.4 ms | 20.6 ms | 32.28% | 0 | 809.32, 800.08, 786.07 |
| 50 | current | 1,192.00 | 8.6 ms | 14.5 ms | 24.02% | 0 | 1,197.35, 1,200.05, 1,178.60 |
| 100 | original | 757.02 | 13.5 ms | 23.3 ms | 52.88% | 0 | 768.52, 754.50, 748.05 |
| 100 | current | 1,137.55 | 9.4 ms | 16.5 ms | 42.65% | 0 | 1,139.37, 1,146.37, 1,126.92 |

p50 and p95 cover successful calls only. They are the request times that k6 reports, rounded to 0.1 ms, which leave out the time to open a connection.

- Current completes 48% to 50% more calls per second.
- The number of 503 answers hardly changed: 152,933 in the original and 152,251 in current with 100 clients. The rate is lower because more calls succeed.
- More than 10 clients do not add throughput in either version.

### E. Cost of turning off loop unrolling

The runtime turns off V8's loop unrolling. That optimization can remove the checks that let V8 stop a script, and an endless loop that allocated memory then ignored the heap limit. This experiment measures the price. The script (`scripts/loops.js`) takes about 1 second and runs 30 times per round.

| Version | Runs | p50 | p95 | p50 by round |
|---|---:|---:|---:|---|
| current (off) | 90 | 948.19 ms | 1,008.42 ms | 961.41, 936.53, 938.75 |
| unrolling-on | 90 | 753.57 ms | 761.77 ms | 756.65, 751.15, 752.58 |

The script takes 26% longer with unrolling off. It has only small, simple loops, which are the ones V8 unrolls, so this is close to the worst case. Other scripts were not measured.

## Rounds that differed by more than 10%

A, B and C got 2 extra rounds. D and E did not need them.

- A: only p95 and the control varied. The p50 of every version stayed within 10%.
- B and C: only the original varied. Its failures depend on timing, but the cause of the variation was not investigated.

## Limits

- One laptop, with the load generator, the API, MinIO and Redis sharing the same 8 CPUs.
- Cold start does not include the time of a full API call.
- The load test uses the smallest possible function.
- In D, both versions completed fewer calls per second than in the short smoke runs of 5 seconds. The cause is not known. The 60 second rounds agree with each other, so only those are reported.
- The base images are pinned, but the Debian packages installed on top of them are not.

## Run it

This needs a Mac with Apple silicon, Docker and about 30 minutes, plus a few minutes to build the versions the first time.

```bash
bench/run.sh all          # build, run every experiment, print the tables
bench/run.sh coldstart    # A
bench/run.sh parallel     # B
bench/run.sh logs         # C
bench/run.sh load         # D
bench/run.sh loops        # E
bench/run.sh summary      # print the tables again from the CSV files
```

Run `bench/run.sh build` before a single experiment. Add `--smoke` before the command for a short test run, which writes to `bench/smoke`. A full run replaces the files in `results`.
