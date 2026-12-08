# A 上的直连入口（不经过 Cloudflare）

> **2026-12-08 已退役**：备案接入通过后，正式入口改为 A 上的 `/opt/edge`
> （Caddy 80/443 + DNSPod 泛域名证书）。本目录的 8443 自签入口仅保留作历史参考；
> 回滚 Cloudflare 时不需要它。

```
浏览器 ──TLS:8443──▶ Caddy（本目录）──http──▶ 127.0.0.1:9000 门户
                                               └─ 门户按 Host 分发 → 127.0.0.1:<localPort>
                                                  → ssh -R → 站点机 → 内网系统
```

Cloudflare 现在只负责两件事：DNS 和"帮你避开 80/443 的备案限制"。备案接入完成后这两件事
都不需要它，直连就能用，而且延迟从 1.4–3.8s 降到 0.1–0.4s。

## 与其它栈的关系

| 目录 | 作用 | 停掉会怎样 |
|---|---|---|
| `/opt/intranet-portal` | 门户本体（compose 项目 `intranet-portal`） | 门户和所有站点 502 |
| `/opt/opengym` | cloudflared + 其他站点（`opengym`） | Cloudflare 入口消失，直连入口不受影响 |
| `/opt/intranet-direct`（本目录） | 直连入口（`intranet-direct`） | 直连入口消失，CF 入口不受影响 |

两条入口可以让 DNS 决定走哪条，互不依赖。

## 当前配置

- 端口 **8443**（`network_mode: host`）
- 证书：**临时自签名**（`certs/tls.crt`，CN/SAN `*.kotlinhero.tech`），浏览器会告警
- 需要京东云安全组放行 `8443/tcp`

自测（在 A 上）：

```bash
curl -sk --resolve intranet.kotlinhero.tech:8443:127.0.0.1 \
     https://intranet.kotlinhero.tech:8443/healthz
```

门户不需要额外配置：请求的 `Host` 带 `:8443` 时，登录跳转、站点入口链接、`Location`
改写都会自动带上这个端口；经 Cloudflare（Host 无端口）时则不带。两条入口可以并存。

只有在反代把端口从 `Host` 里吃掉的情况下，才需要给门户设 `PUBLIC_PORT` 兜底。

## 换真证书

```bash
cd /opt/intranet-direct
CF_Token=<Zone:DNS:Edit> ./issue-cert.sh you@example.com
```

续期（到期前 30 天内才真正续，跑着不花钱）：

```cron
# /etc/cron.d/intranet-direct-cert
17 4 * * * root cd /opt/intranet-direct && CF_Token=<token> ./issue-cert.sh you@example.com >> /var/log/intranet-direct-cert.log 2>&1
```

## 切到 443（备案接入完成后）

1. `sed -i 's/^:8443 {/:443 {/' Caddyfile`
2. `docker compose up -d --force-recreate gateway`
3. 安全组：放行 443，关掉 8443
4. （若之前设过兜底）门户 `.env` 删掉 `PUBLIC_PORT=8443`，`docker compose up -d`
5. DNS：`*.kotlinhero.tech` 从橙云（CF 代理）改成**仅 DNS**，或直接 A 记录指向本机公网 IP
6. 观察一天没问题，再 `docker compose -f /opt/opengym/docker-compose.yml stop cloudflared`

## 回滚

```bash
docker compose -f /opt/intranet-direct/docker-compose.yml down
```

DNS 没改之前 Cloudflare 那条路一直是完整的，随时可以退回去。
