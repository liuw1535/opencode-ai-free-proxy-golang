#!/usr/bin/env bash
# tests/smoke.sh - end-to-end smoke test
# Run from the repo root: bash tests/smoke.sh
#
# Steps: build → start on a random high port → startup-log + HTTP asserts
# (OPTIONS 204 / wrong-key 401 / unknown-path 404) → same-port conflict
# (exit 1 + 端口已占用 diagnostic) → SIGTERM graceful shutdown (exit 0 +
# drain logs) → invalid config.json (exit 1 + 启动失败).
#
# pure bash+curl+go; no lsof/fuser dependency (some Termux installs lack them; port diagnostics fall back to generic checks)
set -e

BIN="$PWD/opencode-proxy"
TMP="$(mktemp -d "${PWD}/.test-tmp.XXXXXX" 2>/dev/null)" || { TMP="${PWD}/.test-tmp.$$"; mkdir -p "$TMP"; }
API_KEY="smoke-test-key"
PID=""
PID2=""

# SAFETY: kill ONLY processes THIS script started ($PID/$PID2 are set from $! of our own subshells). NEVER pkill/fuser -k/killall; occupying processes on a busy port are skipped via retry, never killed.
cleanup() {
  for p in "$PID" "$PID2"; do
    if [ -n "$p" ] && kill -0 "$p" 2>/dev/null; then
      kill -9 "$p" 2>/dev/null || true
      wait "$p" 2>/dev/null || true
    fi
  done
  case "$TMP" in "${PWD}"/.test-tmp.*) rm -rf "$TMP" ;; *) : ;; esac
}
trap cleanup EXIT

step() { echo; echo "==> $1"; }

http_code() {
  curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$@" 2>/dev/null || true
}

# wait_ready polls OPTIONS until the proxy answers 204; notices an early
# process exit (e.g. port already taken) and fails fast.
wait_ready() {
  local p="$1" i code
  for i in $(seq 1 20); do
    code="$(http_code -X OPTIONS "http://127.0.0.1:$p/")"
    if [ "$code" = "204" ]; then
      return 0
    fi
    if ! kill -0 "$PID" 2>/dev/null; then
      echo "      proxy exited early; stderr follows:"
      cat "$TMP/stderr.log" 2>/dev/null || true
      return 1
    fi
    sleep 0.25
  done
  return 1
}

# ---------------------------------------------------------------------------

step "1/6 go build"
go build -o "$BIN" ./cmd/opencode-proxy
[ -x "$BIN" ] || { echo "FAIL: binary not produced"; exit 1; }
echo "      built $BIN"

step "2/6 start proxy on a random high port (34xxx)"
PORT=""
attempt=1
while [ $attempt -le 5 ] && [ -z "$PORT" ]; do
  candidate=$(( 34000 + RANDOM % 6000 ))
  cat > "$TMP/config.json" <<EOF
{
  "port": $candidate,
  "apiKey": "$API_KEY"
}
EOF
  ( cd "$TMP" && exec "$BIN" >"$TMP/stdout.log" 2>"$TMP/stderr.log" ) &
  PID=$!
  if wait_ready "$candidate"; then
    PORT="$candidate"
  else
    kill -9 "$PID" 2>/dev/null || true
    wait "$PID" 2>/dev/null || true
    PID=""
    echo "      port $candidate unusable, retrying…"
  fi
  attempt=$(( attempt + 1 ))
done
[ -n "$PORT" ] || { echo "FAIL: no usable port found"; exit 1; }
echo "      listening on port $PORT (pid $PID)"

step "3/6 startup logs + HTTP assertions"
grep -Fq "listening on http://0.0.0.0:$PORT" "$TMP/stdout.log" \
  || { echo "FAIL: listening line missing"; exit 1; }
grep -Fq "  max body: 100 MB" "$TMP/stdout.log" \
  || { echo "FAIL: max body line missing"; exit 1; }
grep -Fq "  auth:     enabled (API_KEY / config.json apiKey)" "$TMP/stdout.log" \
  || { echo "FAIL: auth enabled line missing"; exit 1; }
echo "      startup log lines OK:"
cat "$TMP/stdout.log"

code="$(http_code -X OPTIONS "http://127.0.0.1:$PORT/")"
echo "      OPTIONS /            -> $code"
[ "$code" = "204" ] || { echo "FAIL: OPTIONS expected 204, got $code"; exit 1; }

code="$(http_code -H "Authorization: Bearer wrong-key" "http://127.0.0.1:$PORT/v1/models")"
echo "      GET /v1/models bad key -> $code"
[ "$code" = "401" ] || { echo "FAIL: models expected 401, got $code"; exit 1; }

code="$(http_code -H "Authorization: Bearer $API_KEY" "http://127.0.0.1:$PORT/v1/does-not-exist")"
echo "      GET /v1/does-not-exist -> $code"
[ "$code" = "404" ] || { echo "FAIL: unknown path expected 404, got $code"; exit 1; }

step "4/6 second instance on the same port must fail"
( cd "$TMP" && exec "$BIN" >"$TMP/conflict.stdout" 2>"$TMP/conflict.stderr" ) &
PID2=$!
set +e
wait "$PID2"
code2=$?
set -e
PID2=""
echo "      exit code: $code2"
[ "$code2" -eq 1 ] || { echo "FAIL: expected exit 1, got $code2"; exit 1; }
grep -Fq "启动失败" "$TMP/conflict.stderr" \
  || { echo "FAIL: 启动失败 line missing"; exit 1; }
grep -Eq "端口 ${PORT} 已被占用|未能自动检测到占用进程" "$TMP/conflict.stderr" \
  || { echo "FAIL: port-conflict diagnostic missing"; exit 1; }
echo "      conflict diagnostics OK:"
cat "$TMP/conflict.stderr"

step "5/6 SIGTERM graceful shutdown"
kill -TERM "$PID"
set +e
wait "$PID"
code=$?
set -e
PID=""
echo "      exit code: $code"
[ "$code" -eq 0 ] || { echo "FAIL: expected exit 0, got $code"; exit 1; }
grep -Fq "收到退出信号" "$TMP/stdout.log" "$TMP/stderr.log" \
  || { echo "FAIL: 收到退出信号 log missing"; exit 1; }
grep -Fq "所有连接已关闭" "$TMP/stdout.log" "$TMP/stderr.log" \
  || { echo "FAIL: 所有连接已关闭 log missing"; exit 1; }
echo "      graceful shutdown logs OK"

step "6/6 invalid config.json must fail fast"
printf '{"port": %s, "apiKey": "smoke"' "$PORT" > "$TMP/config.json"
set +e
( cd "$TMP" && exec "$BIN" >"$TMP/bad.stdout" 2>"$TMP/bad.stderr" )
code=$?
set -e
echo "      exit code: $code"
[ "$code" -eq 1 ] || { echo "FAIL: expected exit 1, got $code"; exit 1; }
grep -Fq "启动失败" "$TMP/bad.stderr" \
  || { echo "FAIL: 启动失败 line missing"; exit 1; }
echo "      bad-config diagnostics OK:"
cat "$TMP/bad.stderr"

echo
echo "ALL SMOKE CHECKS PASSED (port $PORT)"