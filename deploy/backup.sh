#!/bin/bash
# 门户每日备份：只备份 ./data（sites.json / agents.json / audit.log / agent 二进制）。
# 与 stack 的 backup.sh 保持同样的风格（保留 14 份）。
set -euo pipefail
cd "$(dirname "$0")"

DEST="${BACKUP_DIR:-/root/intranet-portal-backups}"
mkdir -p "$DEST"
tar czf "$DEST/data-$(date +%F).tar.gz" data/
ls -1t "$DEST"/data-*.tar.gz | tail -n +15 | xargs -r rm -f
echo "已备份到 $DEST/data-$(date +%F).tar.gz"
