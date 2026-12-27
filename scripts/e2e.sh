#!/usr/bin/env bash
# Deploys and runs functions on a stack that is already running.
# Set VORTEX_API_TOKEN to the token that the stack was started with, if any.
set -euo pipefail

api=http://localhost:8080
dashboard=http://localhost:3000
token="${VORTEX_API_TOKEN:-}"
response=$(mktemp)
trap 'rm -f "$response"' EXIT

# post <expected status> <url> <token> <body> saves the response body in $response
post() {
  local status
  status=$(curl -sS -o "$response" -w '%{http_code}' -X POST "$2" \
    -H "Authorization: Bearer $3" \
    -H "Content-Type: application/json" \
    -H "Origin: $dashboard" \
    -d "$4")
  if [ "$status" != "$1" ]; then
    echo "FAIL: POST $2 returned $status, expected $1"
    cat "$response"
    exit 1
  fi
}

# check <description> <jq condition> tests the saved response
check() {
  if ! jq -e "$2" "$response" > /dev/null; then
    echo "FAIL: $1"
    cat "$response"
    exit 1
  fi
  echo "ok: $1"
}

# Compose waits for the backend but not for the dashboard
curl -sS -o /dev/null --retry 30 --retry-delay 1 --retry-all-errors "$dashboard"
echo "ok: the dashboard page loads"

curl -sS --fail -o /dev/null "$dashboard/api/health"
echo "ok: the dashboard can reach the backend"

post 201 "$api/deploy" "$token" '{"code": "console.log(\"hello\"); return { sum: 1 + 2 };"}'
id=$(jq -r .function_id "$response")
echo "ok: deployed $id"

post 200 "$api/execute/$id" "$token" '{}'
check "the output is correct" '.output == { "sum": 3 }'
check "the log is returned" '.logs | length == 1 and .[0].level == "log" and .[0].message == "hello"'

# No token is sent here, because the dashboard server must add it
post 200 "$dashboard/api/execute/$id" "" '{}'
check "the dashboard can run the function" '.output == { "sum": 3 }'

post 201 "$api/deploy" "$token" '{"code": "console.log(\"before\"); throw new Error(\"boom\");"}'
failing_id=$(jq -r .function_id "$response")
post 422 "$api/execute/$failing_id" "$token" '{}'
check "a script error returns 422 with the message" '.message | contains("boom")'
check "a script error returns the logs so far" '.logs[0].message == "before"'

node "$(dirname "$0")/live_logs.mjs"
node "$(dirname "$0")/memory_limit.mjs"

if [ -n "$token" ]; then
  post 401 "$api/execute/$id" "wrong-token" '{}'
  echo "ok: a wrong token returns 401"
fi

echo "All end-to-end checks passed"
