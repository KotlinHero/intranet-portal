#!/usr/bin/env bash
# 端到端自测：起假上游 + portal，逐条验证关键行为。
# 用法（仓库任意位置）：bash scripts/smoke.sh
#   PORT_UP=29111 PORT_PORTAL=9333 bash scripts/smoke.sh   # 端口被占用时换一个
set -uo pipefail

cd "$(dirname "$0")/.." || exit 1

PORT_UP="${PORT_UP:-20011}"
PORT_PORTAL="${PORT_PORTAL:-9000}"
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

fail() { printf '\033[31m错误\033[0m: %s\n' "$1" >&2; exit 1; }

ok()   { PASS=$((PASS+1)); printf '  \033[32m✓\033[0m %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); printf '  \033[31m✗\033[0m %s\n    期望 %s，实际 %s\n' "$1" "$2" "$3"; }
check() { # name expected actual
  if [[ "$2" == "$3" ]]; then ok "$1"; else bad "$1" "$2" "$3"; fi
}

# 前置检查：缺东西就立刻说清楚，不要跑出一串 000 让人猜。
command -v curl >/dev/null 2>&1 || fail "找不到 curl"
# Windows 上 WSL 里的 bash 通常没有 go；要用 Git Bash 并把 Go 加进 PATH。
command -v go >/dev/null 2>&1 || fail "找不到 go（Windows 上请用 Git Bash，并确认 go 在 PATH 里）"
[[ -f data/sites.example.json ]] || fail "缺少 data/sites.example.json"
[[ -f scripts/fake-upstream.py ]] || fail "缺少 scripts/fake-upstream.py"

# 找一个真能跑的 python（Windows 上 python3 常是商店占位符）
PY=""
for c in python3 python; do
  if "$c" -c 'import sys' >/dev/null 2>&1; then PY="$c"; break; fi
done
[[ -n "$PY" ]] || fail "找不到可用的 python"

cp data/sites.example.json "$DATA/sites.json" || fail "复制示例清单失败"

# agent 分发用：假二进制放进 <data>/agent（默认 AGENT_DIST_DIR），
# 文件名必须符合 intranet-agent-<版本>-windows-<arch>.exe 约定。
mkdir -p "$DATA/agent"
printf 'MZtest-agent-386' > "$DATA/agent/intranet-agent-0.1.0-windows-386.exe"

# 假上游的端口必须与清单里的 localPort 一致，否则反代会打到一个没人听的端口。
"$PY" - "$DATA/sites.json" "$PORT_UP" <<'PYCODE' || fail "改写示例清单的 localPort 失败"
import json, sys

path, port = sys.argv[1], int(sys.argv[2])
with open(path, encoding="utf-8") as f:
    conf = json.load(f)
demo = next((s for s in conf["sites"] if s.get("slug") == "demo"), None)
if demo is None:
    sys.exit("data/sites.example.json 里缺少 slug=demo 的站点")
demo["localPort"] = port
with open(path, "w", encoding="utf-8") as f:
    json.dump(conf, f, ensure_ascii=False, indent=2)
    f.write("\n")
PYCODE

"$PY" scripts/fake-upstream.py --port "$PORT_UP" >/dev/null 2>&1 &
UP_PID=$!

# 等上游真的在听
for _ in $(seq 1 20); do
  if curl -s -o /dev/null -m 1 "http://127.0.0.1:$PORT_UP/demo/index.html"; then break; fi
  sleep 0.2
done
if ! curl -s -o /dev/null -m 1 "http://127.0.0.1:$PORT_UP/demo/index.html"; then
  fail "假上游没有起来（$PY --port $PORT_UP）"
fi

# 只允许 PORT_UP 这一个端口，方便把 PORT_UP 换到区间外做验证。
go run ./cmd/portal -listen "127.0.0.1:$PORT_PORTAL" -data "$DATA" \
  -base-domain "$BASE" -portal-host "$PORTAL_HOST" \
  -port-min "$PORT_UP" -port-max "$PORT_UP" >"$DATA/portal.log" 2>&1 &
PORTAL_PID=$!

# 等 portal 真的能应答：首次 go run 要编译，固定 sleep 3 在慢机器上会误判。
ready=""
for _ in $(seq 1 80); do
  if curl -fsS -o /dev/null -m 1 -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/healthz" 2>/dev/null; then
    ready=1
    break
  fi
  sleep 0.25
done
if [[ -z "$ready" ]]; then
  echo "portal 没有起来（127.0.0.1:$PORT_PORTAL），日志尾部：" >&2
  tail -n 20 "$DATA/portal.log" >&2
  exit 1
fi

code() { curl -s -o /dev/null -w '%{http_code}' -m 5 "$@"; }
loc()  { curl -s -D - -o /dev/null -m 5 "$@" | tr -d '\r' | awk 'tolower($1)=="location:"{print $2}'; }

echo "portal 基础"
check "门户首页 200"         200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/")"
check "/healthz 200"         200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/healthz")"
check "/api/sites 200"       200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/api/sites")"

echo "agent 分发（登录后的下载入口）"
check "/agent 页面 200"       200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/agent")"
check "agent 下载 200"        200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/agent/download?arch=386")"
check "下载内容就是那个 exe"  "MZtest-agent-386" \
  "$(curl -s -m 5 -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/agent/download?arch=386")"
check "未发布的架构 404"      404 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/agent/download?arch=amd64")"
check "/api/agents 200"      200 "$(code -H "Host: $PORTAL_HOST" "http://127.0.0.1:$PORT_PORTAL/api/agents")"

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
for _ in $(seq 1 20); do
  [[ "$(code -H "Host: demo.$BASE" -H 'Accept: text/html' "http://127.0.0.1:$PORT_PORTAL/demo/index.html")" == 503 ]] && break
  sleep 0.25
done
check "上游不可达 503"       503 "$(code -H "Host: demo.$BASE" -H 'Accept: text/html' "http://127.0.0.1:$PORT_PORTAL/demo/index.html")"

echo
printf '通过 %d 项，失败 %d 项\n' "$PASS" "$FAIL"
[[ "$FAIL" -eq 0 ]]
