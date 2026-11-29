#!/usr/bin/env bash
# 门户的自动部署入口 —— 在 A 上以 root 运行，由 GitHub Actions 通过 ssh 触发。
#
# 协议（CI 侧）：
#   tar -C <源码树> -cf - . | ssh deploy@A          # 不指定命令，ssh 走 authorized_keys 里的强制命令
#
# authorized_keys 里绑的是：
#   command="sudo -n /usr/local/bin/portal-deploy",no-pty,no-port-forwarding,...
# 也就是"只允许部署 main 最新代码"，拿不到任何 shell。
#
# 流程：收 tar → 原子换入 <src> → 保存当前镜像为回滚点 → 调仓库里的 deploy/install.sh
#       （构建 + 重启 + 60s 健康检查）→ 失败则回滚镜像与源码。
#
# 安装：sudo deploy/ci-setup-a.sh 会把本文件复制到 /usr/local/bin/portal-deploy。
set -euo pipefail

DEPLOY_DIR="${DEPLOY_DIR:-/opt/intranet-portal}"
SRC_DIR="${SRC_DIR:-/opt/intranet-portal-src}"
LOG="${LOG:-/var/log/portal-deploy.log}"
IMAGE="${IMAGE:-ghcr.io/kotlinhero/intranet-portal:latest}"
ROLLBACK_TAG="${ROLLBACK_TAG:-intranet-portal:rollback}"

if [[ -d "$(dirname "$LOG")" && -w "$(dirname "$LOG")" ]]; then
  exec > >(tee -a "$LOG") 2>&1
fi

say()  { printf '==> %s\n' "$*"; }
note() { printf '     %s\n' "$*"; }
die()  { printf '\033[31m错误\033[0m: %s\n' "$*" >&2; exit 1; }

[[ "$(id -u)" -eq 0 ]] || die "需要 root（由 sudoers 只放行本脚本）"
command -v docker >/dev/null 2>&1 || die "找不到 docker"
[[ -d "$DEPLOY_DIR" ]] || die "部署目录不存在: $DEPLOY_DIR（先手工跑一次 deploy/install.sh）"

say "$(date -Is) 开始部署"

TMP=$(mktemp -d "${SRC_DIR}.incoming.XXXXXX")
trap 'rm -rf "$TMP"' EXIT

# --- 1. 收包 ---------------------------------------------------------------
say "接收源码包（stdin）"
tar -x -C "$TMP" --no-same-owner --no-same-permissions -f - || die "解包失败（空包或不是 tar？）"

for f in go.mod Dockerfile docker-compose.yml deploy/install.sh; do
  [[ -f "$TMP/$f" ]] || die "包内缺少 $f —— 不是门户仓库，或打包方式变了"
done

SHA="$(cat "$TMP/.deploy-sha" 2>/dev/null || echo unknown)"
rm -f "$TMP/.deploy-sha"
say "提交: $SHA"

# 防止 symlink 逃逸（git archive 不产生，但收包方不能假设对面可信）
if [[ -n "$(find "$TMP" -type l -print -quit)" ]]; then
  die "包内包含符号链接，拒绝部署"
fi

chown -R root:root "$TMP"

# --- 2. 换源码（旧目录留作 .prev，便于人工对照/回滚）--------------------------
if [[ -d "$SRC_DIR" ]]; then
  rm -rf "${SRC_DIR}.prev"
  mv "$SRC_DIR" "${SRC_DIR}.prev"
  note "上一版源码已移到 ${SRC_DIR}.prev"
fi
mv "$TMP" "$SRC_DIR"
trap - EXIT
say "源码已就位: $SRC_DIR"

# --- 3. 回滚点：把当前镜像打成固定 tag --------------------------------------
have_rollback=0
if docker image inspect "$IMAGE" >/dev/null 2>&1; then
  docker tag "$IMAGE" "$ROLLBACK_TAG"
  have_rollback=1
  note "当前镜像已保存为 $ROLLBACK_TAG"
else
  note "没有正在使用的镜像（首次部署），失败时无回滚点"
fi

rollback() {
  [[ $have_rollback -eq 1 ]] || { printf '没有可回滚的镜像，保持现状\n' >&2; return 1; }
  say "回滚镜像 → $IMAGE"
  docker tag "$ROLLBACK_TAG" "$IMAGE"
  if [[ -d "${SRC_DIR}.prev/deploy" ]]; then
    "$SRC_DIR/deploy/install.sh" --src "${SRC_DIR}.prev" --dir "$DEPLOY_DIR" --no-build
  else
    ( cd "$DEPLOY_DIR" && docker compose up -d --no-build )
  fi
}

# --- 4. 构建 + 重启 + 健康检查（install.sh 自带 60s 等待与失败退出）----------
say "执行 deploy/install.sh（构建镜像 → 重启容器 → 健康检查）"
set +e
"$SRC_DIR/deploy/install.sh" --src "$SRC_DIR" --dir "$DEPLOY_DIR"
rc=$?
set -e

if [[ $rc -ne 0 ]]; then
  printf '\033[31m部署失败\033[0m（install.sh 退出码 %d），开始回滚\n' "$rc" >&2
  rollback || true
  die "已回滚到上一个版本；详细日志：$LOG 与 docker compose logs"
fi

# --- 5. 确保容器真的跑上了新镜像 -------------------------------------------
# install.sh 只做 `docker compose up -d`：镜像 tag 永远是 :latest，Compose 会认为
# "配置没变"从而不复位容器（实测过：构建成功但 StartedAt 没变，跑的还是旧镜像）。
# 所以这里显式对比镜像 ID，必要时强制重建并重新等健康检查。
CONTAINER="${CONTAINER:-intranet-portal}"
wait_healthy() {
  local i
  for i in $(seq 1 30); do
    if ( cd "$DEPLOY_DIR" && docker compose exec -T portal /portal -healthcheck ) >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  return 1
}

running_image=$(docker inspect -f '{{.Image}}' "$CONTAINER" 2>/dev/null || true)
built_image=$(docker image inspect -f '{{.Id}}' "$IMAGE" 2>/dev/null || true)
if [[ -n "$running_image" && -n "$built_image" && "$running_image" != "$built_image" ]]; then
  say "容器仍跑在旧镜像上，强制重建（--force-recreate）"
  set +e
  ( cd "$DEPLOY_DIR" && docker compose up -d --force-recreate )
  rc2=$?
  set -e
  if [[ $rc2 -ne 0 ]] || ! wait_healthy; then
    ( cd "$DEPLOY_DIR" && docker compose logs --tail=60 portal ) || true
    printf '\033[31m强制重建后健康检查未通过\033[0m，开始回滚\n' >&2
    rollback || true
    die "已回滚到上一个版本；详细日志：$LOG"
  fi
  say "已切换到新镜像 ${built_image:7:12}"
else
  note "容器已在新镜像上 ${built_image:7:12}"
fi

say "$(date -Is) 部署成功: $SHA"
note "回滚点仍保留为 $ROLLBACK_TAG（可用 docker tag 手动切回）"
