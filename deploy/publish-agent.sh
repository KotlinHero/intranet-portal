#!/bin/bash
# 发布新版本 agent 到门户（自动更新靠它）。
#
#   ./deploy/publish-agent.sh <agent-版本号>
#
# 前提：在 agent 仓库里已经 `make build`（amd64）或 `make build386`（32 位），
#       构建时带上门户地址，安装时就不用再问：
#         PORTAL=https://intranet.example.com make build
#         PORTAL=https://intranet.example.com make build386
# 且本脚本能 ssh 到 portal 所在机器。
#
# 发完之后，门户 `/agent` 页面（登录后）立刻能下载到同一个文件 —— 首次安装和
# 自动更新共用这一份产物。
set -euo pipefail

VERSION="${1:?用法: publish-agent.sh <version>，例如 0.3.1}"
AGENT_REPO="${AGENT_REPO:-../intranet-agent}"
ARCH="${ARCH:-amd64}"
REMOTE="${REMOTE:-portal-host}"
DATA_DIR="${DATA_DIR:-/opt/intranet-portal/data}"

if [[ "$ARCH" == "386" ]]; then
  src="$AGENT_REPO/dist/intranet-agent-386.exe"
else
  src="$AGENT_REPO/dist/intranet-agent.exe"
fi
[ -f "$src" ] || { echo "找不到 $src，先在 agent 仓库 make build"; exit 1; }

name="intranet-agent-${VERSION}-windows-${ARCH}.exe"
tmp=$(mktemp -d)
cp "$src" "$tmp/$name"

ssh "$REMOTE" "mkdir -p $DATA_DIR/agent"
scp -q "$tmp/$name" "$REMOTE:$DATA_DIR/agent/$name"

echo "已发布 $name"
echo "校验:"
ssh "$REMOTE" "ls -l $DATA_DIR/agent/ && sha256sum $DATA_DIR/agent/$name"
echo
echo "agent 会在下一个更新窗口（默认 02:00-05:00）自动升级；"
echo "要立即生效：在 agent 机器上把 updateWindow 改成 always，或等窗口。"
echo
echo "32 位 Win7 需要两个架构都发布："
echo "  ARCH=amd64 ./deploy/publish-agent.sh 0.3.1"
echo "  ARCH=386   ./deploy/publish-agent.sh 0.3.1"
rm -rf "$tmp"
