#!/usr/bin/env bash
# 申请真实泛域名证书（Let's Encrypt，DNS-01，走 Cloudflare API）。
#
#   CF_Token=xxxxxxxx ./issue-cert.sh you@example.com
#
# CF_Token 权限：Zone → DNS → Edit，范围只勾 kotlinhero.tech 这个 zone。
# DNS-01 不需要 80/443，也不影响备案检查；CF 继续当 DNS 服务商就行。
# 证书装到本目录 certs/，然后让 Caddy 重新加载。
set -euo pipefail

EMAIL="${1:?用法: CF_Token=... ./issue-cert.sh <邮箱>}"
: "${CF_Token:?需要 CF_Token（Zone:DNS:Edit）}"

cd "$(dirname "$0")"
mkdir -p acme.sh certs

DOMAIN="${DOMAIN:-kotlinhero.tech}"

echo "== 申请 $DOMAIN + *.$DOMAIN（Let's Encrypt，EC-256）"
docker run --rm \
  -e CF_Token -e CF_Account_ID="${CF_Account_ID:-}" \
  -v "$PWD/acme.sh:/acme.sh" \
  neilpang/acme.sh --issue --server letsencrypt \
  --dns dns_cf --keylength ec-256 \
  -d "$DOMAIN" -d "*.$DOMAIN" \
  --accountemail "$EMAIL"

echo "== 安装到 certs/"
docker run --rm \
  -e CF_Token -e CF_Account_ID="${CF_Account_ID:-}" \
  -v "$PWD/acme.sh:/acme.sh" -v "$PWD/certs:/certs" \
  neilpang/acme.sh --install-cert -d "$DOMAIN" --ecc \
  --key-file /certs/tls.key \
  --fullchain-file /certs/tls.crt

chmod 600 certs/tls.key
chmod 644 certs/tls.crt

echo "== 让 Caddy 重新加载证书"
docker compose exec -T gateway caddy reload --config /etc/caddy/Caddyfile ||
  docker compose up -d --force-recreate gateway

echo "== 证书信息"
openssl x509 -in certs/tls.crt -noout -subject -issuer -dates
echo
echo "续期：到期前 30 天内重跑同一条命令即可（仓库里的 cron 示例在 README）。"
