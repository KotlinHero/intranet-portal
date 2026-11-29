#!/usr/bin/env bash
# 在 A 上一次性开启"GitHub Actions 自动部署/自动上传 agent"。幂等，可重复执行。
#
#   ./deploy/ci-setup-a.sh --portal-key /tmp/portal-ci.pub --agent-key /tmp/agent-ci.pub
#
# 两种模式：
#   默认（--user root）：把两条公钥写进 **root 的 authorized_keys**，各自绑成强制命令。
#        A 上没有 sudo 时用这个 —— 少一个可提权的用户，边界反而更小。
#   --user <普通用户>：建用户 + 写 /etc/sudoers.d/，强制命令写成 "sudo -n /usr/local/bin/…"。
#
# 共同点：
#   1. 把 ci-deploy.sh / ci-agent-receive.sh 装到 /usr/local/bin（root 所有，
#      **不**随仓库更新 —— 改这两个脚本后需要重跑本脚本，这是一条安全边界）；
#   2. authorized_keys 里只维护一段托管区块，手工密钥原样保留；
#   3. 入口是强制命令（command="…"），CI 拿不到 shell。
#
# 跑完之后去 GitHub 仓库设置里填 secrets（脚本末尾会打印清单）：
#   DEPLOY_HOST / DEPLOY_USER / DEPLOY_SSH_KEY / DEPLOY_KNOWN_HOSTS
set -euo pipefail

USER_NAME="${USER_NAME:-root}"
INSTALL_BIN="${INSTALL_BIN:-/usr/local/bin}"
SUDOERS_FILE="${SUDOERS_FILE:-/etc/sudoers.d/intranet-portal-ci}"
PORTAL_KEY=""
AGENT_KEY=""
WITH_AGENT=1
DEPLOY_DIR="${DEPLOY_DIR:-/opt/intranet-portal}"

say()  { printf '==> %s\n' "$*"; }
note() { printf '     %s\n' "$*"; }
die()  { printf '\033[31m错误\033[0m: %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
用法：sudo deploy/ci-setup-a.sh [选项]

  --portal-key <文件>   portal 仓库 CI 的公钥（ssh-ed25519 ... 一行）
  --agent-key <文件>    intranet-agent 仓库 CI 的公钥；不给则沿用已存在的配置
  --user <名字>         CI 登录用户；默认 root（写 root 的 authorized_keys，不需要 sudo）
  --no-agent            只装门户部署，不装 agent 上传接收器
  -h, --help            显示本帮助
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --portal-key) PORTAL_KEY="$2"; shift 2 ;;
    --agent-key)  AGENT_KEY="$2"; shift 2 ;;
    --user)       USER_NAME="$2"; shift 2 ;;
    --no-agent)   WITH_AGENT=0; shift ;;
    -h|--help)    usage; exit 0 ;;
    *)            printf '未知参数: %s\n\n' "$1" >&2; usage >&2; exit 2 ;;
  esac
done

[[ "$(id -u)" -eq 0 ]] || die "需要 root"
[[ "$(uname -s)" == "Linux" ]] || die "只能在 A（Linux）上运行"

AS_ROOT=0
[[ "$USER_NAME" == "root" ]] && AS_ROOT=1
SUDO_PREFIX=""
if [[ $AS_ROOT -eq 0 ]]; then
  command -v sudo >/dev/null 2>&1 || die "以普通用户运行需要 sudo（或改用 --user root）"
  command -v visudo >/dev/null 2>&1 || die "找不到 visudo（需要 sudo 包）"
  SUDO_PREFIX="sudo -n "
fi

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

# --- 1. 用户 ---------------------------------------------------------------
if [[ $AS_ROOT -eq 1 ]]; then
  say "模式：强制命令直接写在 root 的 authorized_keys（不需要 sudo）"
else
  if id "$USER_NAME" >/dev/null 2>&1; then
    say "用户 $USER_NAME 已存在"
  else
    say "创建用户 $USER_NAME"
    useradd --create-home --shell /bin/bash "$USER_NAME"
    passwd -l "$USER_NAME" >/dev/null 2>&1 || true
  fi
fi
HOME_DIR=$(getent passwd "$USER_NAME" | cut -d: -f6)
[[ -n "$HOME_DIR" ]] || die "无法确定 $USER_NAME 的 home"

# --- 2. 安装脚本（root 所有；仓库更新不会自动覆盖，需要重跑本脚本）---------
say "安装 $INSTALL_BIN/portal-deploy"
install -m 0755 -o root -g root "$HERE/ci-deploy.sh" "$INSTALL_BIN/portal-deploy"

if [[ $WITH_AGENT -eq 1 ]]; then
  say "安装 $INSTALL_BIN/agent-receive"
  install -m 0755 -o root -g root "$HERE/ci-agent-receive.sh" "$INSTALL_BIN/agent-receive"
fi

# --- 3. sudoers（仅普通用户模式；root 模式不需要）---------------------------
if [[ $AS_ROOT -eq 0 ]]; then
  say "写 $SUDOERS_FILE"
  entries="$INSTALL_BIN/portal-deploy"
  [[ $WITH_AGENT -eq 1 ]] && entries="$entries, $INSTALL_BIN/agent-receive"
  tmp_sudoers=$(mktemp)
  cat >"$tmp_sudoers" <<EOF
# 由 intranet-portal/deploy/ci-setup-a.sh 生成；删除本文件即取消 CI 部署能力
Defaults:$USER_NAME !requiretty
$USER_NAME ALL=(root) NOPASSWD: $entries
EOF
  visudo -cf "$tmp_sudoers" >/dev/null || { rm -f "$tmp_sudoers"; die "sudoers 语法校验失败"; }
  install -m 0440 -o root -g root "$tmp_sudoers" "$SUDOERS_FILE"
  rm -f "$tmp_sudoers"
fi

# --- 4. authorized_keys（一条密钥一个强制命令）-----------------------------
PORTAL_LINE=""
if [[ -n "$PORTAL_KEY" ]]; then
  [[ -f "$PORTAL_KEY" ]] || die "找不到 --portal-key 文件: $PORTAL_KEY"
  PORTAL_LINE=$(grep -hE '^(ssh-ed25519|ecdsa-sha2-nistp256|ssh-rsa) ' "$PORTAL_KEY" | head -1)
  [[ -n "$PORTAL_LINE" ]] || die "--portal-key 里没有可用的公钥行"
fi

AGENT_LINE=""
if [[ $WITH_AGENT -eq 1 && -n "$AGENT_KEY" ]]; then
  [[ -f "$AGENT_KEY" ]] || die "找不到 --agent-key 文件: $AGENT_KEY"
  AGENT_LINE=$(grep -hE '^(ssh-ed25519|ecdsa-sha2-nistp256|ssh-rsa) ' "$AGENT_KEY" | head -1)
  [[ -n "$AGENT_LINE" ]] || die "--agent-key 里没有可用的公钥行"
fi

AUTH_KEYS="$HOME_DIR/.ssh/authorized_keys"
install -d -m 0700 -o "$USER_NAME" -g "$(id -gn "$USER_NAME")" "$HOME_DIR/.ssh"

# 保留手工加的密钥：只维护 BEGIN/END 之间的托管段。
BEGIN_MARK="# BEGIN intranet-portal ci (managed by ci-setup-a.sh)"
END_MARK="# END intranet-portal ci"
{
  if [[ -f "$AUTH_KEYS" ]]; then
    awk -v b="$BEGIN_MARK" -v e="$END_MARK" '
      $0==b {skip=1; next}
      $0==e {skip=0; next}
      !skip {lines[++n]=$0; if ($0 != "") last=n}
      END {for (i=1; i<=last; i++) print lines[i]}
    ' "$AUTH_KEYS"
  fi
  echo "$BEGIN_MARK"
  if [[ -n "$PORTAL_LINE" ]]; then
    printf 'command="%s%s/portal-deploy",no-pty,no-port-forwarding,no-agent-forwarding,no-X11-forwarding %s portal-ci\n' \
      "$SUDO_PREFIX" "$INSTALL_BIN" "$PORTAL_LINE"
  fi
  if [[ -n "$AGENT_LINE" ]]; then
    printf 'command="%s%s/agent-receive",no-pty,no-port-forwarding,no-agent-forwarding,no-X11-forwarding %s agent-ci\n' \
      "$SUDO_PREFIX" "$INSTALL_BIN" "$AGENT_LINE"
  fi
  echo "$END_MARK"
} >"$AUTH_KEYS.tmp"
chown "$USER_NAME:$(id -gn "$USER_NAME")" "$AUTH_KEYS.tmp"
chmod 0600 "$AUTH_KEYS.tmp"
mv -f "$AUTH_KEYS.tmp" "$AUTH_KEYS"

# agent 上传需要写门户数据目录（容器里由 portal 写，这里是 CI 直写）
if [[ $WITH_AGENT -eq 1 ]]; then
  install -d -m 0700 "$DEPLOY_DIR/data" "$DEPLOY_DIR/data/agent"
fi

COUNT=$(grep -c '^command="' "$AUTH_KEYS" 2>/dev/null || echo 0)
say "完成：$USER_NAME 现有 $COUNT 条 CI 强制命令密钥"
echo
cat <<EOF
下一步（在各自仓库的 Settings 里填）：

  Secrets
    DEPLOY_HOST          A 的公网地址
    DEPLOY_USER          $USER_NAME
    DEPLOY_SSH_KEY       对应公钥的 ed25519 私钥（整份，含 BEGIN/END 行）
    DEPLOY_KNOWN_HOSTS   \$(ssh-keyscan -t ed25519 <A> 2>/dev/null)

  Variables（可选）
    PORTAL_URL           agent 仓库用：https://<门户域名>

  校验（在任意机器上，用私钥）：
    ssh -i <私钥> $USER_NAME@<A> </dev/null   # 期望输出部署日志或"空包"错误，而不是 shell

  改了 ci-deploy.sh / ci-agent-receive.sh 之后记得重跑本脚本（它们不随仓库自动更新）。
EOF
