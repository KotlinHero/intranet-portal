#!/usr/bin/env bash
# agent 二进制的接收端 —— 在 A 上以 root 运行，由 intranet-agent 仓库的 CI 触发。
#
# 协议（CI 侧）：
#   tar -C out -cf - *.exe | ssh deploy@A
#
# 只接受 tar 里形如 intranet-agent-<版本>-windows-<arch>.exe 的普通文件，
# 校验大小后原子落进门户的 AGENT_DIST_DIR。门户的 /agent 页面与自动更新立刻可见
# （agentdist 每次请求都会重新扫描目录，不用重启容器）。
set -euo pipefail

DATA_DIR="${DATA_DIR:-/opt/intranet-portal/data/agent}"
LOG="${LOG:-/var/log/agent-receive.log}"
MIN_SIZE="${MIN_SIZE:-1000000}" # 1MB：正常的 agent exe 是 7~12MB

NAME_RE='^intranet-agent-[0-9][0-9A-Za-z.+~_-]*-windows-(amd64|386|arm64)\.exe$'

if [[ -d "$(dirname "$LOG")" && -w "$(dirname "$LOG")" ]]; then
  exec > >(tee -a "$LOG") 2>&1
fi

say() { printf '==> %s\n' "$*"; }
die() { printf '\033[31m错误\033[0m: %s\n' "$*" >&2; exit 1; }

[[ "$(id -u)" -eq 0 ]] || die "需要 root"
command -v sha256sum >/dev/null 2>&1 || die "找不到 sha256sum"

say "$(date -Is) 接收 agent 二进制"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

tar -x -C "$TMP" --no-same-owner --no-same-permissions -f - || die "解包失败（空包或不是 tar？）"

shopt -s nullglob
files=("$TMP"/*)
[[ ${#files[@]} -gt 0 ]] || die "包内没有任何文件"

# 先全量校验，再落盘：避免"放进去一半才发现第二个文件不对"
for f in "${files[@]}"; do
  base=$(basename "$f")
  [[ -f "$f" ]] || die "只接受普通文件，收到目录/链接: $base"
  [[ "$base" =~ $NAME_RE ]] || die "文件名不符合约定: $base（应为 intranet-agent-<版本>-windows-<arch>.exe）"
  size=$(stat -c %s "$f")
  [[ "$size" -ge "$MIN_SIZE" ]] || die "$base 只有 $size 字节，不像打包好的 exe"
done

mkdir -p "$DATA_DIR"
for f in "${files[@]}"; do
  base=$(basename "$f")
  install -m 0644 -o root -g root "$f" "$DATA_DIR/.$base.tmp"
  mv -f "$DATA_DIR/.$base.tmp" "$DATA_DIR/$base"
  printf '  ✓ %s  %s\n' "$base" "$(sha256sum "$DATA_DIR/$base" | cut -d' ' -f1)"
done

say "当前可下发的产物："
ls -1sh "$DATA_DIR"/*.exe 2>/dev/null | sed 's/^/     /' || true
say "$(date -Is) 完成"
