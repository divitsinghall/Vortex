#!/usr/bin/env bash
# Runs the benchmarks. See usage below.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: bench/run.sh [--smoke] <command>

  all        build, run every experiment, print the summary
  build      build one image per version
  coldstart  A. time of the whole runtime process
  parallel   B. parallel calls to one function
  logs       C. live log lines delivered
  load       D. load with 10, 50 and 100 clients
  loops      E. cost of turning off V8 loop unrolling
  summary    print the tables from the CSV files

--smoke makes short runs and writes to bench/smoke instead of bench/results.

If a number that summary.mjs compares differs by more than 10% between the rounds,
the whole experiment gets 2 extra rounds. All rounds are kept and reported.
EOF
  exit 2
}

bench=$(cd "$(dirname "$0")" && pwd)
repo=$(dirname "$bench")
worktrees="${BENCH_WORKTREES:-$(dirname "$repo")/vortex-bench-worktrees}"

node_image=node:22-bookworm-slim@sha256:c88745c2d38bc82ba20d2bdfdb18423b1d2b8968dbcfc6dbae140044ed14b31e
k6_image=grafana/k6:1.8.3@sha256:2cd9cd09e4119340a122aaf06f30cf3009c19db23b87954909fba0d3eda58e08

# unrolling-on is current without the flag that turns loop unrolling off
all_versions="original before-snapshot after-snapshot current unrolling-on"

commit_of() {
  case "$1" in
    original) echo 968940f ;;
    before-snapshot) echo e090c8b ;;
    after-snapshot) echo 7e2c8b9 ;;
    # main when the benchmarks were written
    current | unrolling-on) echo 01d1ebf ;;
  esac
}

mode=full
out="$bench/results"
rounds=3
cold_warmup=20
cold_runs=300
parallel_calls=500
log_runs=20
load_seconds=60
loop_warmup=3
loop_runs=30
if [ "${1:-}" = "--smoke" ] || [ "${BENCH_MODE:-}" = smoke ]; then
  if [ "${1:-}" = "--smoke" ]; then
    shift
  fi
  mode=smoke
  out="$bench/smoke"
  rounds=2
  cold_warmup=5
  cold_runs=30
  parallel_calls=100
  log_runs=3
  load_seconds=5
  loop_warmup=1
  loop_runs=3
fi

compose() {
  docker compose -f "$bench/docker-compose.yml" "$@"
}

# in_order <round> <versions> prints the versions, reversed in even rounds, so that
# a slow change such as heat does not always hit the same version
in_order() {
  local round=$1
  shift
  if [ $((round % 2)) = 1 ]; then
    echo "$@"
    return
  fi
  local reversed=""
  local version
  for version in "$@"; do
    reversed="$version $reversed"
  done
  echo "$reversed"
}

# start_measurement <experiment> <round> <version> <clients> records the conditions
start_measurement() {
  echo "$(date '+%H:%M:%S') $1, round $2, $3, clients: $4"
  local load
  load=$(sysctl -n vm.loadavg | awk '{print $2}')
  echo "$1,$2,$3,$4,$(date -u '+%Y-%m-%dT%H:%M:%SZ'),$load" >> "$out/conditions.csv"
}

# start_file <name> <header> replaces an old result
start_file() {
  echo "$2" > "$out/$1.csv"
}

# start_shared <file> <header> <experiment> removes the old rows of one experiment
start_shared() {
  if [ ! -f "$out/$1" ]; then
    echo "$2" > "$out/$1"
  fi
  grep -v "^$3," "$out/$1" > "$out/shared.tmp" || true
  mv "$out/shared.tmp" "$out/$1"
}

# log_processes <experiment> <round> <before|after> records what uses the CPU of the Mac
log_processes() {
  local now
  now=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
  # The first sample of top has no CPU values yet, so only the second one is kept
  top -l 2 -n 10 -o cpu -stats pid,cpu,command | tail -10 \
    | awk -v prefix="$1,$2,$3,$now" '{
        name = $3
        for (i = 4; i <= NF; i++) name = name " " $i
        gsub(",", " ", name)
        print prefix "," $1 "," $2 "," name
      }' >> "$out/processes.csv" \
    || echo "Could not record the processes of the Mac"
}

build() {
  mkdir -p "$worktrees"
  local version
  for version in $all_versions; do
    local tree="$worktrees/$version"
    if [ ! -d "$tree" ]; then
      git -C "$repo" worktree add --detach "$tree" "$(commit_of "$version")"
      if [ "$version" = unrolling-on ]; then
        git -C "$tree" apply "$bench/unrolling-on.patch"
      fi
    fi
    echo "Building $version"
    docker build --platform linux/arm64 -f "$bench/Dockerfile" --build-context "bench=$bench" \
      -t "vortex-bench:$version" "$tree"
  done
}

record_environment() {
  {
    echo "Date: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
    echo "Mac model: $(sysctl -n hw.model)"
    echo "Chip: $(sysctl -n machdep.cpu.brand_string), $(sysctl -n hw.ncpu) cores"
    echo "Mac memory: $(($(sysctl -n hw.memsize) / 1073741824)) GiB"
    echo "macOS: $(sw_vers -productVersion) ($(sw_vers -buildVersion))"
    echo "Power: $(pmset -g batt | head -1)"
    echo "Docker client: $(docker version --format '{{.Client.Version}}')"
    echo "Docker server: $(docker version --format '{{.Server.Platform.Name}}, engine {{.Server.Version}}')"
    echo "Docker CPUs: $(docker info --format '{{.NCPU}}')"
    echo "Docker memory: $(docker info --format '{{.MemTotal}}') bytes"
    echo "Docker kernel: $(docker info --format '{{.KernelVersion}} {{.Architecture}}')"
    echo "Benchmark scripts: $(git -C "$repo" rev-parse HEAD)"
    echo
    echo "Versions (commit, image ID, sha256 of vortex-runtime):"
    local version
    for version in $all_versions; do
      echo "$version $(git -C "$repo" rev-parse "$(commit_of "$version")")" \
        "$(docker image inspect --format '{{.Id}}' "vortex-bench:$version")" \
        "$(docker run --rm --network none "vortex-bench:$version" sha256sum /usr/local/bin/vortex-runtime | cut -d' ' -f1)"
    done
    echo
    echo "Pinned images:"
    grep -h '@sha256' "$bench/Dockerfile" "$bench/docker-compose.yml" | sed -E 's/^ *(FROM|image:) //; s/ AS .*//' | sort -u
    echo "$node_image"
    echo "$k6_image"
  } > "$out/environment.txt"
}

# time_runs <image version> <warmup> <runs> <expected text> <command...>
time_runs() {
  local version=$1
  shift
  docker run --rm --network none "vortex-bench:$version" timer "$@"
}

coldstart_round() {
  local round=$1
  local version
  # The control is /bin/echo, which shows how much of the time is the timer itself
  for version in $(in_order "$round" original before-snapshot after-snapshot current control); do
    start_measurement coldstart "$round" "$version" 1
    if [ "$version" = control ]; then
      time_runs current "$cold_warmup" "$cold_runs" '"output":1' /bin/echo '"output":1' \
        | sed "s/^/$round,$version,/" >> "$out/coldstart.csv"
    else
      time_runs "$version" "$cold_warmup" "$cold_runs" '"output":1' vortex-runtime /scripts/return1.js \
        | sed "s/^/$round,$version,/" >> "$out/coldstart.csv"
    fi
  done
}

loops_round() {
  local round=$1
  local version
  for version in $(in_order "$round" current unrolling-on); do
    start_measurement loops "$round" "$version" 1
    time_runs "$version" "$loop_warmup" "$loop_runs" '"output":{"result":' vortex-runtime /scripts/loops.js \
      | sed "s/^/$round,$version,/" >> "$out/loops.csv"
  done
}

# Every measurement gets a new stack, so nothing is left over from the one before
start_stack() {
  export BENCH_VERSION=$1
  compose up -d --wait --quiet-pull 2> "$out/compose.log" || { cat "$out/compose.log"; exit 1; }
}

stop_stack() {
  compose down -v 2> "$out/compose.log" || { cat "$out/compose.log"; exit 1; }
}

# count_api_log <experiment> <round> <version> <clients> counts the statuses in the
# request log of the API, to check them against what the client saw
count_api_log() {
  compose logs --no-log-prefix --no-color api \
    | sed -nE 's/.*"POST [^ ]*\/execute\/[^"]*" from [^ ]+ - ([0-9]{3}) .*/\1/p' \
    | sort | uniq -c \
    | awk -v prefix="$1,$2,$3,$4" '{ print prefix "," $2 "," $1 }' >> "$out/api_log.csv"
}

run_client() {
  docker run --rm --network vortex-bench_default -v "$bench/client.mjs:/client.mjs:ro" \
    "$node_image" node /client.mjs "$@"
}

parallel_round() {
  local round=$1
  local version
  for version in $(in_order "$round" original current); do
    start_stack "$version"
    start_measurement parallel "$round" "$version" 10
    run_client parallel "$parallel_calls" 10 | sed "s/^/$round,$version,/" >> "$out/parallel.csv"
    count_api_log parallel "$round" "$version" 10
    stop_stack
  done
}

logs_round() {
  local round=$1
  local version
  for version in $(in_order "$round" original current); do
    start_stack "$version"
    start_measurement logs "$round" "$version" 1
    run_client logs "$log_runs" | sed "s/^/$round,$version,/" >> "$out/logs.csv"
    count_api_log logs "$round" "$version" 1
    stop_stack
  done
}

load_round() {
  local round=$1
  local version clients
  local raw
  raw=$(mktemp -d)
  for clients in 10 50 100; do
    for version in $(in_order "$round" original current); do
      start_stack "$version"
      start_measurement load "$round" "$version" "$clients"
      docker rm -f vortex-bench-k6 > /dev/null 2>&1 || true
      # The raw output stays in the container during the run, because a shared folder is slower
      docker run --name vortex-bench-k6 --network vortex-bench_default \
        -v "$bench/load.js:/load.js:ro" -e "CLIENTS=$clients" -e "SECONDS=$load_seconds" \
        "$k6_image" run --quiet --no-usage-report --out csv=/tmp/raw.csv.gz /load.js > "$out/k6.log" 2>&1 \
        || { cat "$out/k6.log"; exit 1; }
      docker cp -q vortex-bench-k6:/tmp/raw.csv.gz "$raw/raw.csv.gz"
      docker rm vortex-bench-k6 > /dev/null
      docker run --rm --network none -v "$raw:/raw:ro" -v "$bench/group_load.mjs:/group_load.mjs:ro" \
        "$node_image" node /group_load.mjs /raw/raw.csv.gz \
        | sed "s/^/$round,$version,$clients,$load_seconds,/" >> "$out/load.csv"
      count_api_log load "$round" "$version" "$clients"
      stop_stack
    done
  done
  rm -r "$raw"
}

start_experiment() {
  case "$1" in
    coldstart | loops) start_file "$1" "round,version,run,us,ok" ;;
    parallel) start_file "$1" "round,version,call,status,ok,ms" ;;
    logs) start_file "$1" "round,version,run,status,printed,returned,delivered" ;;
    load) start_file "$1" "round,version,clients,seconds,status,ms,count" ;;
  esac
  start_shared conditions.csv "experiment,round,version,clients,started,host_load" "$1"
  start_shared processes.csv "experiment,round,when,time,pid,cpu,command" "$1"
  start_shared api_log.csv "experiment,round,version,clients,status,count" "$1"
  start_shared extra_rounds.csv "experiment,reason" "$1"
  start_shared failures.csv "experiment,round,time" "$1"
}

# run_rounds <experiment> <first> <last> returns 1 if a round failed
run_rounds() {
  local round
  for round in $(seq "$2" "$3"); do
    log_processes "$1" "$round" before
    # A new process, because bash ignores set -e in a function whose result is tested
    if ! BENCH_MODE=$mode bash "$0" one-round "$1" "$round"; then
      echo "FAILED: $1, round $round. Its data so far is kept."
      echo "$1,$round,$(date -u '+%Y-%m-%dT%H:%M:%SZ')" >> "$out/failures.csv"
      log_processes "$1" "$round" after
      return 1
    fi
    log_processes "$1" "$round" after
  done
}

run_experiment() {
  start_experiment "$1"
  if ! run_rounds "$1" 1 "$rounds"; then
    return
  fi

  local reasons
  if ! reasons=$(summary "$1"); then
    echo "FAILED: $1, comparison of the rounds. Its data is kept."
    echo "$1,comparison,$(date -u '+%Y-%m-%dT%H:%M:%SZ')" >> "$out/failures.csv"
    return
  fi
  if [ -n "$reasons" ]; then
    echo "Rounds differ by more than 10%, so $1 gets 2 extra rounds:"
    echo "$reasons"
    # Quoted, because the reasons contain commas
    echo "$reasons" | sed "s/.*/$1,\"&\"/" >> "$out/extra_rounds.csv"
    run_rounds "$1" $((rounds + 1)) $((rounds + 2)) || true
  fi
}

summary() {
  docker run --rm --network none -v "$bench/summary.mjs:/summary.mjs:ro" -v "$out:/results" \
    "$node_image" node /summary.mjs /results "$@"
}

command="${1:-}"

# Used by run_rounds
if [ "$command" = one-round ]; then
  export BENCH_VERSION=current
  trap 'docker rm -f vortex-bench-k6 > /dev/null 2>&1; compose down -v > /dev/null 2>&1' EXIT
  "$2_round" "$3"
  exit
fi

case "$command" in
  all | build | coldstart | parallel | logs | load | loops | summary) ;;
  *) usage ;;
esac

mkdir -p "$out"
if [ "$command" = summary ]; then
  summary
  exit
fi

# Keeps the Mac awake until this script ends
caffeinate -i -w $$ &

if [ "$command" = build ] || [ "$command" = all ]; then
  build
fi
if [ "$command" = build ]; then
  exit
fi

for version in $all_versions; do
  if ! docker image inspect "vortex-bench:$version" > /dev/null 2>&1; then
    echo "The image for $version is missing. Run: bench/run.sh build"
    exit 1
  fi
done

record_environment

if [ "$command" = all ]; then
  for experiment in coldstart parallel logs load loops; do
    run_experiment "$experiment"
  done
  summary
else
  run_experiment "$command"
fi

if [ "$(wc -l < "$out/failures.csv")" -gt 1 ]; then
  echo "Some experiments failed:"
  cat "$out/failures.csv"
  exit 1
fi
