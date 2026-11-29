#!/usr/bin/env bash
# 在 A 上安装/升级门户（P0 第 1、2、7 步的脚本化版本）。
#
#   sudo ./deploy/install.sh --uplink-host 203.0.113.10 --base-domain example.com
#   sudo ./deploy/install.sh --with-backup-cron     # 已装过：补装每日备份
#   sudo ./deploy/install.sh --status               # 看容器状态与健康检查
#   ./deploy/install.sh --dry-run --uplink-host ... # 只打印计划，不落盘
#
# 幂等：已存在的 .env 不会被覆盖；重跑 = 同步 HEAD → 重建镜像 → 重启容器。
set -euo pipefail

DEPLOY_DIR="${DEPLOY_DIR:-/opt/intranet-portal}"
SRC_DIR="${SRC_DIR:-}"
UPLINK_HOST="${UPLINK_HOST:-}"
BASE_DOMAIN="${BASE_DOMAIN:-}"
PORTAL_HOST="${PORTAL_HOST:-}"
KEYS_DIR_SET=0
if [[ -n "${AUTHORIZED_KEYS_DIR:-}" ]]; then KEYS_DIR_SET=1; fi
AUTHORIZED_KEYS_DIR="${AUTHORIZED_KEYS_DIR:-/home/tunnel/.ssh}"
WITH_CRON=0
DRY_RUN=0
NO_BUILD=0
STATUS_ONLY=0
CRON_FILE="${CRON_FILE:-/etc/cron.d/intranet-portal-backup}"

say()  { printf '==> %s\n' "$*"; }
note() { printf '     %s\n' "$*"; }
warn() { printf '\033[33m警告\033[0m: %s\n' "$*" >&2; }
die()  { printf '\033[31m错误\033[0m: %s\n' "$*" >&2; exit 1; }
run()  {
  if [[ $DRY_RUN -eq 1 ]]; then
    printf '     [dry-run] %s\n' "$*"
  else
    "$@"
  fi
}

usage() {
  cat <<'EOF'
用法：deploy/install.sh [选项]

  --uplink-host <host>          A 的公网 IP/域名（agent 的 ssh 上行目标；首次必填）
  --base-domain <domain>        站点域名后缀，如 example.com（首次必填）
  --portal-host <host>          门户域名（默认 intranet.<base-domain>）
  --authorized-keys-dir <dir>   宿主机上 tunnel 的 .ssh 目录（默认 /home/tunnel/.ssh）
  --dir <dir>                   部署目录（默认 /opt/intranet-portal）
  --src <dir>                   源码目录（默认脚本所在仓库根目录）
  --no-build                    跳过镜像构建，直接用现有镜像启动
  --with-backup-cron            安装每日 03:30 的备份 cron（需要 root）
  --status                      只查看容器状态与健康检查
  --dry-run                     只打印将执行的动作，不写任何文件
  -h, --help                    显示本帮助
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --uplink-host)          UPLINK_HOST="$2"; shift 2 ;;
    --base-domain)          BASE_DOMAIN="$2"; shift 2 ;;
    --portal-host)          PORTAL_HOST="$2"; shift 2 ;;
    --authorized-keys-dir)  AUTHORIZED_KEYS_DIR="$2"; KEYS_DIR_SET=1; shift 2 ;;
    --dir)                  DEPLOY_DIR="$2"; shift 2 ;;
    --src)                  SRC_DIR="$2"; shift 2 ;;
    --no-build)             NO_BUILD=1; shift ;;
    --with-backup-cron)     WITH_CRON=1; shift ;;
    --status)               STATUS_ONLY=1; shift ;;
    --dry-run)              DRY_RUN=1; shift ;;
    -h|--help)              usage; exit 0 ;;
    *)                      printf '未知参数: %s\n\n' "$1" >&2; usage >&2; exit 2 ;;
  esac
done

[[ "$(uname -s)" == "Linux" ]] || die "这个脚本只用于 Linux（A 服务器）；本地验证请用 --dry-run"
command -v docker >/dev/null 2>&1 || die "找不到 docker"
docker compose version >/dev/null 2>&1 || die "需要 docker compose v2（docker compose version 失败）"

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
[[ -n "$SRC_DIR" ]] || SRC_DIR=$(cd "$SCRIPT_DIR/.." && pwd)
[[ -f "$SRC_DIR/docker-compose.yml" && -f "$SRC_DIR/Dockerfile" && -f "$SRC_DIR/go.mod" ]] \
  || die "--src 不像门户仓库根目录：$SRC_DIR"

ENV_FILE="$DEPLOY_DIR/.env"
env_get() { sed -n "s/^$1=//p" "$ENV_FILE" 2>/dev/null | tail -n 1 || true; }
new_token() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32
  else
    od -An -N32 -tx1 /dev/urandom | tr -d ' \n'
  fi
}

if [[ $STATUS_ONLY -eq 1 ]]; then
  [[ -d "$DEPLOY_DIR" ]] || die "未安装：$DEPLOY_DIR 不存在"
  cd "$DEPLOY_DIR"
  docker compose ps
  if docker compose exec -T portal /portal -healthcheck; then
    echo "健康检查：通过"
    exit 0
  fi
  echo "健康检查：失败" >&2
  docker compose logs --tail=40 portal || true
  exit 1
fi

if [[ $DRY_RUN -eq 0 ]]; then
  mkdir -p "$DEPLOY_DIR" || die "无法创建 $DEPLOY_DIR（请用 sudo）"
  [[ -w "$DEPLOY_DIR" ]] || die "$DEPLOY_DIR 不可写（请用 sudo）"
fi
if [[ $WITH_CRON -eq 1 && $DRY_RUN -eq 0 && $EUID -ne 0 && "$CRON_FILE" == /etc/* ]]; then
  die "--with-backup-cron 需要 root（要写 $CRON_FILE）"
fi

same_dir=0
if [[ -d "$DEPLOY_DIR" ]] && [[ "$(cd "$SRC_DIR" && pwd -P)" == "$(cd "$DEPLOY_DIR" && pwd -P)" ]]; then
  same_dir=1
fi

if [[ $same_dir -eq 1 ]]; then
  say "源码目录就是部署目录（$DEPLOY_DIR），跳过同步"
elif git -C "$SRC_DIR" rev-parse --git-dir >/dev/null 2>&1; then
  if [[ -n "$(git -C "$SRC_DIR" status --porcelain)" ]]; then
    note "注意：源仓库有未提交改动，部署的是 HEAD $(git -C "$SRC_DIR" rev-parse --short HEAD)"
  fi
  say "同步 git HEAD 到 $DEPLOY_DIR"
  if [[ $DRY_RUN -eq 1 ]]; then
    note "[dry-run] git -C $SRC_DIR archive HEAD | tar -x -C $DEPLOY_DIR"
  else
    git -C "$SRC_DIR" archive --format=tar HEAD | tar -x -C "$DEPLOY_DIR"
  fi
else
  say "复制源码到 $DEPLOY_DIR（排除 .git / node_modules / data / .env）"
  if [[ $DRY_RUN -eq 1 ]]; then
    note "[dry-run] tar -C $SRC_DIR --exclude=.git --exclude=web/node_modules --exclude=data --exclude=.env | tar -x -C $DEPLOY_DIR"
  else
    tar -C "$SRC_DIR" \
      --exclude=.git --exclude=web/node_modules --exclude=data --exclude=.env \
      -cf - . | tar -x -C "$DEPLOY_DIR"
  fi
fi

say "准备数据目录：$DEPLOY_DIR/data"
run install -d -m 0700 "$DEPLOY_DIR/data" "$DEPLOY_DIR/data/agent"

if [[ -f "$ENV_FILE" ]]; then
  say "沿用已有 $ENV_FILE（不覆盖）"
  for k in ADMIN_TOKEN AGENT_TOKEN UPLINK_HOST BASE_DOMAIN PORTAL_HOST; do
    [[ -n "$(env_get "$k")" ]] || die "$ENV_FILE 缺少 $k=...（脚本不会覆盖已有配置，请手工补上）"
  done
  [[ $DRY_RUN -eq 1 ]] || chmod 600 "$ENV_FILE"
  # compose 从 .env 读 AUTHORIZED_KEYS_DIR；缺了就补一行，避免脚本检查的目录和容器挂载的对不上。
  env_keys=$(env_get AUTHORIZED_KEYS_DIR)
  if [[ -z "$env_keys" ]]; then
    say "补充 AUTHORIZED_KEYS_DIR=$AUTHORIZED_KEYS_DIR 到 .env"
    if [[ $DRY_RUN -eq 0 ]]; then printf '\nAUTHORIZED_KEYS_DIR=%s\n' "$AUTHORIZED_KEYS_DIR" >>"$ENV_FILE"; fi
  else
    if [[ $KEYS_DIR_SET -eq 1 && "$env_keys" != "$AUTHORIZED_KEYS_DIR" ]]; then
      note "注意：.env 已有 AUTHORIZED_KEYS_DIR=$env_keys，以 .env 为准（忽略 --authorized-keys-dir）"
    fi
    AUTHORIZED_KEYS_DIR="$env_keys"
  fi
  # 老 .env 没有登录密码：补生成，不覆盖已有值。
  for k in PORTAL_PASSWORD SESSION_SECRET; do
    if [[ -z "$(env_get "$k")" ]]; then
      say "补充 $k 到 .env"
      if [[ $DRY_RUN -eq 0 ]]; then printf '\n%s=%s\n' "$k" "$(new_token)" >>"$ENV_FILE"; fi
    fi
  done
  if [[ -z "$(env_get AUTH_SESSION_TTL)" ]]; then
    say "补充 AUTH_SESSION_TTL=168h 到 .env"
    if [[ $DRY_RUN -eq 0 ]]; then printf '\nAUTH_SESSION_TTL=168h\n' >>"$ENV_FILE"; fi
  fi
else
  [[ -n "$UPLINK_HOST" ]] || die "首次安装需要 --uplink-host（A 的公网 IP/域名）"
  [[ -n "$BASE_DOMAIN" ]] || die "首次安装需要 --base-domain（例如 example.com）"
  [[ -n "$PORTAL_HOST" ]] || PORTAL_HOST="intranet.$BASE_DOMAIN"
  say "生成 $ENV_FILE（随机令牌，权限 600）"
  if [[ $DRY_RUN -eq 1 ]]; then
    note "[dry-run] 写入 BASE_DOMAIN=$BASE_DOMAIN PORTAL_HOST=$PORTAL_HOST UPLINK_HOST=$UPLINK_HOST 与随机 ADMIN_TOKEN/AGENT_TOKEN"
  else
    umask 077
    cat >"$ENV_FILE" <<EOF
BASE_DOMAIN=$BASE_DOMAIN
PORTAL_HOST=$PORTAL_HOST
ADMIN_TOKEN=$(new_token)
AGENT_TOKEN=$(new_token)
PORTAL_PASSWORD=$(new_token)
SESSION_SECRET=$(new_token)
AUTH_SESSION_TTL=168h
AUTH_COOKIE_DOMAIN=
UPLINK_USER=tunnel
UPLINK_HOST=$UPLINK_HOST
UPLINK_PORT=22
AUTHORIZED_KEYS_DIR=$AUTHORIZED_KEYS_DIR
AGENT_UPDATE_MODE=auto
LOG_LEVEL=info
EOF
    chmod 600 "$ENV_FILE"
    umask 022
  fi
fi

say "收集 A 的 SSH host key（供 agent 写 known_hosts，避免 TOFU）"
HOST_KEYS_FILE="$DEPLOY_DIR/data/uplink_host_keys"
if [[ $DRY_RUN -eq 1 ]]; then
  note "[dry-run] 从 /etc/ssh/ssh_host_*_key.pub 收集 host key 到 $HOST_KEYS_FILE"
else
  mkdir -p "$DEPLOY_DIR/data"
  if [[ ! -s "$HOST_KEYS_FILE" ]]; then
    : >"$HOST_KEYS_FILE"
    for f in /etc/ssh/ssh_host_ed25519_key.pub /etc/ssh/ssh_host_ecdsa_key.pub /etc/ssh/ssh_host_rsa_key.pub; do
      [[ -r "$f" ]] && cat "$f" >>"$HOST_KEYS_FILE"
    done
    chmod 644 "$HOST_KEYS_FILE"
    if [[ -s "$HOST_KEYS_FILE" ]]; then
      say "已写入 $(wc -l <"$HOST_KEYS_FILE") 个 host key：$HOST_KEYS_FILE"
    else
      warn "没有找到 /etc/ssh/ssh_host_*_key.pub；agent 首次连接会 TOFU。可手工把 A 的公钥放到 $HOST_KEYS_FILE 后重启容器"
    fi
  else
    say "沿用已有 $HOST_KEYS_FILE"
  fi
fi

say "检查 authorized_keys 目录：$AUTHORIZED_KEYS_DIR"
if [[ $DRY_RUN -eq 1 ]]; then
  note "[dry-run] install -d -m 0700 $AUTHORIZED_KEYS_DIR"
else
  install -d -m 0700 "$AUTHORIZED_KEYS_DIR" \
    || die "无法创建 $AUTHORIZED_KEYS_DIR（容器要在这里写 authorized_keys，通常需要 sudo）"
  if [[ $EUID -eq 0 ]] && id tunnel >/dev/null 2>&1; then
    chown tunnel:tunnel "$AUTHORIZED_KEYS_DIR"
  fi
fi

if [[ $DRY_RUN -eq 1 ]]; then
  note "[dry-run] cd $DEPLOY_DIR && docker compose config -q"
  if [[ $NO_BUILD -eq 1 ]]; then
    note "[dry-run] docker compose up -d --no-build"
  else
    note "[dry-run] docker compose build && docker compose up -d"
  fi
  note "[dry-run] docker compose exec -T portal /portal -healthcheck（最多等 60s）"
  echo
  say "dry-run 结束，没有修改任何文件"
  exit 0
fi

cd "$DEPLOY_DIR"
say "校验 compose 配置"
docker compose config -q

if [[ $NO_BUILD -eq 1 ]]; then
  say "启动容器（不构建镜像）"
  docker compose up -d --no-build
else
  say "构建镜像（首次需要几分钟）"
  docker compose build
  say "启动容器"
  docker compose up -d
fi

say "等待健康检查（最多 60s）"
healthy=0
for _ in $(seq 1 30); do
  if docker compose exec -T portal /portal -healthcheck >/dev/null 2>&1; then
    healthy=1
    break
  fi
  sleep 2
done
if [[ $healthy -eq 0 ]]; then
  docker compose logs --tail=60 portal || true
  die "容器健康检查未通过（上面是最近日志）"
fi
say "健康检查通过"

if [[ $WITH_CRON -eq 1 ]]; then
  say "安装每日备份 cron（03:30）：$CRON_FILE"
  cat >"$CRON_FILE" <<EOF
# 由 intranet-portal/deploy/install.sh 生成；删除本文件即取消
30 3 * * * root /bin/bash $DEPLOY_DIR/deploy/backup.sh >> /var/log/intranet-portal-backup.log 2>&1
EOF
  chmod 0644 "$CRON_FILE"
fi

PORTAL_HOST=$(env_get PORTAL_HOST)
cat <<EOF

完成。
  部署目录 : $DEPLOY_DIR
  门户域名 : ${PORTAL_HOST}
  数据目录 : $DEPLOY_DIR/data（sites.json / agents.json / audit.log / agent/）
  令牌     : 见 $ENV_FILE（权限 600，不要提交或外传）

下一步（P0 剩余、需人工决策）：
  1. cloudflared ingress：门户域名 + *.BASE_DOMAIN → 127.0.0.1:9000
  2. 登录密码见 $ENV_FILE 的 PORTAL_PASSWORD（会话默认 7 天；改密码会让所有会话失效）
  3. agent 侧用 .env 里的 AGENT_TOKEN + UPLINK_HOST 初始化
  4. 云厂商安全组 / sshd 收口见 $DEPLOY_DIR/docs/TODO.md 的 P1
EOF
