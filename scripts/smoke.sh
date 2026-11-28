#!/usr/bin/env bash
# M0 端到端自测：起假上游 + portal，逐条验证关键行为。
# 用法（在仓库根目录）：bash scripts/smoke.sh
set -uo pipefail

PORT_UP=20011
PORT_PORTAL=9000
PORTAL_HOST=intranet.example.com
BASE=example.com
DATA=$(mktemp -d)
PASS=0
FAIL=0

cleanup() {
  [[ -n "${PORTAL_PID:-}" ]] && kill "$PORTAL_PID" 2>/dev/null
  [[ -n "${UP_PID:-}" ]] && kill "$UP_PID" 2>/dev/null
  rm -rf "$DATA"
}
trap cleanup EXIT

ok()   { PASS=$((PASS+1)); printf '  \033[32m✓\033[0m %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); printf '  \033[31m✗\033[0m %s\n    期望 %s，实际 %s\n' "$1" "$2" "$3"; }
check() { # name expected actual
  if [[ "$2" == "$3" ]]; then ok "$1"; else bad "$1" "$2" "$3"; fi
}

cp data/sites.example.json "$DATA/sites.json"

# 找一个真能跑的 python（Windows 上 python3 常是商店占位符）
PY=""
for c in python3 python; do
  if "$c" -c 'import sys' >/dev/null 2>&1; then PY="$c"; break; fi
done
if [[ -z "$PY" ]]; then echo "找不到可用的 python" >&2; exit 1; fi

"$PY" scripts/fake-upstream.py --port "$PORT_UP" >/dev/null 2>&1 &
UP_PID=$!

# 等上游真的在听
for _ in $(seq 1 20); do
  if curl -s -o /dev/null -m 1 "http://127.0.0.1:$PORT_UP/demo/index.html"; then break; fi
  sleep 0.2
done
if ! curl -s -o /dev/null -m 1 "http://127.0.0.1:$PORT_UP/demo/index.html"; then
  echo "假上游没有起来（$PY）" >&2; exit 1
fi

go run ./cmd/portal -listen "127.0.0.1:$PORT_PORTAL" -data "$DATA" \
  -base-domain "$BASE" -portal-host "$PORTAL_HOST" >/dev/null 2>&1 &
PORTAL_PID=$!
sleep 3

code() { curl -s -o /dev/null -w '%{http_code}' -m 5 "$@"; }
loc()  { curl -s -D - -o /dev/null -m 5 "$@" | tr -d '\r' | awk 'tolower($1)=="location:"{print $2}'; }

echo "portal 基础"
check "门户首页 200"         200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/")"
check "/healthz 200"         200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/healthz")"
check "/api/sites 200"       200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/api/sites")"

echo "站点反代"
check "入口页 200"           200 "$(code -H "Host: demo.$BASE" "http://127.0.0.1:$PORT_PORTAL/demo/index.html")"
check "静态资源 200"         200 "$(code -H "Host: demo.$BASE" "http://127.0.0.1:$PORT_PORTAL/demo/resources/a.css")"
check "根路径 302"           302 "$(code -H "Host: demo.$BASE" "http://127.0.0.1:$PORT_PORTAL/")"
check "根路径跳到入口页"     "https://demo.$BASE/demo/index.html" \
                             "$(loc -H "Host: demo.$BASE" "http://127.0.0.1:$PORT_PORTAL/")"
check "上游 302 被升级为 https" "https://demo.$BASE/demo/index.html" \
                             "$(loc -H "Host: demo.$BASE" "http://127.0.0.1:$PORT_PORTAL/demo/")"

echo "隔离性"
check "未知子域 404"         404 "$(code -H "Host: nope.$BASE" "http://127.0.0.1:$PORT_PORTAL/")"
check "域外 Host 404"        404 "$(code -H "Host: evil.example.com" "http://127.0.0.1:$PORT_PORTAL/")"
check "深层子域 404"         404 "$(code -H "Host: a.b.$BASE" "http://127.0.0.1:$PORT_PORTAL/")"

echo "故障表现"
kill "$UP_PID" 2>/dev/null; UP_PID=""
sleep 1
check "上游不可达 503"       503 "$(code -H "Host: demo.$BASE" -H 'Accept: text/html' "http://127.0.0.1:$PORT_PORTAL/demo/index.html")"

echo
printf '通过 %d 项，失败 %d 项\n' "$PASS" "$FAIL"
[[ "$FAIL" -eq 0 ]]
