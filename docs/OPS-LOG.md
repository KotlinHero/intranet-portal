> 说明：本文中的 IP / 域名 / 隧道 ID / 站点名均为**脱敏占位**（`203.0.113.0/24`、`198.51.100.0/24` 是 RFC 5737 文档专用地址段，`example.com` 是保留域名）。
> 真实值不进仓库：见 `deploy/inventory.example.yml`。

# 运维变更记录（2026-11-28）

服务器：`203.0.113.10`（Debian 12，云厂商 VM，docker 29.10，主机名 `<host>`）

## 已执行

### 1. Cloudflare Tunnel 改为 host 网络 + 新增 ingress

- `/opt/stack/docker-compose.yml`：`cloudflared` 服务加 `network_mode: host`
  （原因：容器内 `127.0.0.1` 是容器自己，桥接网络摸不到宿主的 `127.0.0.1:40010`）
- `/opt/stack/cloudflared/config.yml`：所有 origin 改为宿主回环地址，并新增两条

| hostname | service |
|---|---|
| stack.example.com | http://127.0.0.1:8080 |
| example.com | http://127.0.0.1:8081 |
| www.example.com | http://127.0.0.1:8081 |
| **demo.example.com** | **http://127.0.0.1:40010** |
| **nav.example.com** | http://127.0.0.1:9000（portal 未就绪，暂时 502） |
| fallback | http_status:404 |

备份：`docker-compose.yml.bak-20261128-184414`、`config.yml.bak-20261128-184414`

### 2. DNS（`cloudflared tunnel route dns`，用服务器上的 cert.pem）

- 新增 `demo.example.com` → `<TUNNEL_ID>.cfargotunnel.com`（CNAME，proxied）
- 新增 `nav.example.com` → 同上

> 更具体的记录优先于通配，所以 `*` 那条指向死源的 A 记录（导致 521）暂未处理，可择机删除。

### 4. 权限收口

**`siteadmin`（B 机使用的账号）**

```diff
- ssh-ed25519 AAAAC3Nza… ops@outloo
+ restrict,port-forwarding,command="/bin/false" ssh-ed25519 AAAAC3Nza… tunnel-only
```

效果：B 机那把密钥只能做端口转发；不能开 shell、不能要 pty、不能转 agent/X11。
（注意：`restrict` 本身不阻止"无 pty 地执行命令"，必须配 `command="/bin/false"`。）

**root 密钥轮换**（同一把私钥原本同时可 root 登录 → B 机被攻破即等于 A 的 root）

```diff
- ssh-ed25519 AAAAC3Nza… slowpolit                    # 已注释禁用（B 机上也有）
+ ssh-ed25519 AAAAC3Nza…VzqofcBGAcMTWpSGAEuii7P/Hub6kOMwf9KHEFHk   # 新密钥，仅存在于你的 Windows
```

本地（Windows）：新增 `~/.ssh/id_ed25519_vps`，`~/.ssh/config` 的 `portal-host` 已指向它。

**新建 `tunnel` 账号**（`useradd -r -m -d /home/tunnel -s /usr/sbin/nologin`，`.ssh/authorized_keys` 已建但为空，等待 B 机生成新密钥后填入 `restrict,permitlisten="127.0.0.1:40010",command="/bin/false"`）。

备份：`/root/.ssh/authorized_keys.bak-20261128-18465*`、`/home/siteadmin/.ssh/authorized_keys.bak-20261128-1846*`

## 验证结果

| 检查 | 结果 |
|---|---|
| `https://example.com/` | 200（1.3s） |
| `https://stack.example.com/` | 200（1.6s） |
| **`https://demo.example.com/demo/index.html`** | **200（1.9s）** |
| `https://demo.example.com/demo/` 的 302 | `location: http://demo.example.com/demo/index.html` → **Host 已正确透传，只需把 http 升级** |
| 旧共享密钥 root 登录 | `Permission denied` ✔ |
| 新密钥 root 登录 | ✔ |
| `siteadmin` 无 pty 执行命令 | 被 `command="/bin/false"` 拦下 ✔ |
| `siteadmin` 做 `-R` 转发 | 正常 ✔（B 机下次重连不受影响） |

## 待办（需要你操作）

1. **云厂商安全组关掉 40010**（现仍是 `0.0.0.0:40010`，医院系统对全网可访问）
2. **Cloudflare 开启 Always Use HTTPS**（SSL/TLS → Edge Certificates），否则 Tomcat 的 302 是 `http://`
3. **Cloudflare Zero Trust → Access**：`*.example.com` 加 Self-hosted 应用 + Allow 两个邮箱
   （需要 API Token 我可以代做；否则控制台 5 分钟）
4. 删除导致 521 的通配 `*` A 记录
5. `demo` 根路径 `/` 目前 404（应用挂在 `/demo`），建议加一条 Redirect Rule：`/` → `/demo/index.html`
6. B 机改造（后续）：`-R 127.0.0.1:40010:192.168.1.10:8080`、新密钥 + `tunnel` 账号、`GatewayPorts no`

## 未验证的风险

- `demo` 登录是否依赖 IE/ActiveX 插件（`html/plugAssistant.html` 实测 404）——需拿真实账号在目标浏览器上走一遍
- cloudflared 连接落地在 `lax11/lax13`（洛杉矶），大陆访问延迟主要来自这里；若不稳定可试 `--protocol http2`

---

## 2026-11-28 晚（M2 联调中发现，待处理）

### 1. `GatewayPorts yes` 会覆盖客户端指定的绑定地址

实测：agent 用的是 `-R 127.0.0.1:20000:<target>`，但 A 上仍然是 `0.0.0.0:20000`。
原因：`sshd_config` 里 `GatewayPorts yes` 会**忽略客户端请求的绑定地址**，强制绑通配。

**要改成 `GatewayPorts no`**（或 `clientspecified`），之后客户端说 `127.0.0.1` 就只绑回环 ——
这也是"隧道端口不暴露公网"的前提。改完需 `systemctl restart ssh`，B 侧的隧道会自动重连。

### 2. 22 端口正在被扫描爆破

`journalctl -u ssh` 里有来自 `198.51.100.77` 的持续尝试（`invalid user ubuntu` 等），
并触发过 `MaxStartups throttling`（表现为偶发 `kex_exchange_identification: ... abort`，
我自己的 SSH 也被打断过两次）。

建议：装 `fail2ban`；`PasswordAuthentication no`（现在只允许密钥）；考虑把 sshd 换到高位端口。

---

## 2026-11-29（P0 门户上线）

- 新建 `/opt/intranet-portal`：源码从本仓库 HEAD 以 tar 方式放到 `/root/intranet-portal-src`（无 `.git`），
  用 `deploy/install.sh --with-backup-cron` 部署；以后升级需重新传源码再重跑。
- A 到 Docker Hub / gcr.io 直连超时：先用 `docker.m.daocloud.io`、`gcr.m.daocloud.io` 拉基础镜像并 retag
  （`node:22-alpine`、`golang:1.25-alpine`、`gcr.io/distroless/static-debian12:nonroot`），再本地 build。
- 镜像 16.8MB（`version=dev`，未打 tag）；容器 host 网络 + 只读根，`compose ps` healthy，`-healthcheck` 通过。
- `.env` 随机生成 ADMIN/AGENT 令牌（600）；`AUTHORIZED_KEYS_DIR` 挂载 `/home/tunnel/.ssh`。
  实测 `/api/agent/register` 能把公钥写进宿主 `authorized_keys` 的托管段（测试 agent 已清理）。
- 门户经 cloudflared `nav.<base-domain> → 127.0.0.1:9000` 公网返回 200。
- ingress 增加 `intranet.<base-domain>` 与 `*.<base-domain> → 127.0.0.1:9000`，`cloudflared tunnel ingress validate`
  通过；重启后 `opengym` 与裸域仍 200。但 `intranet`/随机子域走 DNS 通配 A 直连源站，返回 521 ——
  需把 `*` 改成指向 tunnel 的 CNAME（TODO #6）；门户 `.env` 暂用 `nav`。
- cloudflared metrics 从 `*:20241` 收回 `127.0.0.1:20241`；公网监听只剩 22。
- 备份：`/etc/cron.d/intranet-portal-backup` 每日 03:30；手动执行产出 `data-YYYY-MM-DD.tar.gz` 成功。
- P1 已做：`GatewayPorts no`、`PasswordAuthentication no`、`PermitRootLogin prohibit-password`
  （drop-in `10-portal-hardening.conf`）；实测密钥可登录、密码被拒。fail2ban sshd jail 启动
  （bantime 1h / findtime 10m / maxretry 5），启动时封了 2 个爆破 IP。
- **门户内置登录（替代 Cloudflare Access，ADR-0003）**：新增 `/login`；`.env` 生成
  `PORTAL_PASSWORD`/`SESSION_SECRET`（600）。会话 Cookie `intranet_portal_session`（HttpOnly/Secure/Lax，
  Domain=`.<base-domain>`，7 天）覆盖门户与所有站点子域；豁免 `/healthz`、`/api/agent/*`、`/api/admin/*`。
- 门户域名切到 `intranet.<base-domain>`；`nav.<base-domain>` 未登录会跳 intranet 登录（登录后 404）。
- 实测：未登录 302、错密码 401、正确密码 302 + Cookie、门户/`/api/sites` 200、logout 302；
  `opengym` 与裸域仍 200。
- 未做：安全组 40010（见 TODO P1）；Cloudflare Access 不再需要。

## 2026-11-29（自动交付上线：合并 PR 即部署）

- **A 上没有 sudo**（Debian 12 最小安装），所以 CI 的强制命令直接写进 **root 的
  `authorized_keys`**，不加 sudo 前缀：`command="/usr/local/bin/portal-deploy"` /
  `command="/usr/local/bin/agent-receive"`，附 `no-pty,no-port-forwarding,...`。
  手工加的 3 条密钥原样保留（托管段 `# BEGIN intranet-portal ci` … `# END`）。
- 安装了 `/usr/local/bin/portal-deploy`、`/usr/local/bin/agent-receive`（root:root 0755，
  **不随仓库更新**，改脚本要重跑 `deploy/ci-setup-a.sh`）。
- GitHub Actions secrets：两仓库各 4 个（`DEPLOY_HOST`/`DEPLOY_USER(root)`/`DEPLOY_SSH_KEY`/
  `DEPLOY_KNOWN_HOSTS`）；agent 仓库另有 variable `PORTAL_URL=https://<门户域名>`。
  CI 私钥在本机 `~/.ssh/intranet-portal-ci`、`~/.ssh/intranet-agent-ci`（建议按 TODO #37 定期轮转）。
- 新增 `/opt/intranet-portal-src`：CI 每次把 main 打成 tar 推过来（`.prev` 保留上一版）。
- 合并 main 后实测：门户镜像 `084b92e → 8922178 → 3e471d0`，容器随之重建，`/healthz` 200；
  agent 产物推到 `data/agent/`（`0.4.5`、`0.4.7`），`/agent` 页面立刻列出并可下载（sha256 与 CI 日志一致）。
- **回滚演练**：用一棵故意 `RUN exit 1` 的源码树调 `portal-deploy` → 构建失败 → 自动
  `docker tag rollback` + `up -d --no-build` → 容器未重启（StartedAt 不变）、公网 200、退出码 1。
- **踩到并修掉**：`docker compose up -d` 不会因为镜像重建而复位容器（tag 恒为 `:latest`），
  出现过"部署成功但跑旧镜像"；`ci-deploy.sh` 现在比对镜像 ID 并 `--force-recreate`。
- 实测 GitHub runner → A 的上传带宽很差：12MB 花了 11m26s（≈18KB/s），开 `ssh -C` 后 8m45s。
  仍是整条流水线最慢的一步，见 TODO（对象存储中转）。

## 2026-11-30（备案审核期间：临时恢复旧客户端通道）

背景：京东云备案接入审核中，域名入站仍被云厂商按 SNI/Host 拦截（`https://<A-IP>:8443`
带 SNI 直接 RST，`Host: <域名>` 返回 403 拦截页，只有 `Host: <A-IP>:<port>` 是 200）。
过渡期需要让归档的 `simple-ssh-tunnel-manager` 临时接管数据面，**B 机与旧客户端不做任何改动**。

改之前的关键事实：`/var/log/auth.log` 里旧客户端一直用 **`xuzheng` + 密码**从 `198.51.100.x`
登录（12 次 `Accepted password`，最后一次 2026-11-28 17:20，正是收口前几小时）；
同一 IP 也是 `tunnel` 公钥的来源，即 B 机出口。

改动（只动 A，全部可回滚）：

1. `/etc/ssh/sshd_config` 末尾追加（备份 `sshd_config.bak-*`）：
   - `Match User xuzheng` → `GatewayPorts yes`、`AllowTcpForwarding yes`、
     `AllowAgentForwarding no`、`X11Forwarding no`、`PermitTunnel no`
     旧客户端是 `ssh -NR <port>:<target>`（**不带绑定地址**），`GatewayPorts no` 时只绑回环，
     `公网IP:端口` 必然访问不通。
   - `Match User xuzheng Address 198.51.100.x/32` → `PasswordAuthentication yes`
     密码面**只对 B 机出口 IP 开放**，其它来源仍然只允许公钥；`tunnel`/`root` 两项都保持 no。
   - **`Match` 必须写在 `sshd_config` 末尾**：该文件第一行是 `Include sshd_config.d/*.conf`，
     把 `Match` 放进 drop-in 会让其后的全局指令变成非法配置（`sshd -t` 直接报错）。
   - 已验证 sshd 9.2 支持 `PasswordAuthentication`/`GatewayPorts` 在 `Match` 内生效
     （`sshd -T -C user=…,addr=…` 逐项确认）。
2. `/etc/fail2ban/jail.local` 的 `[DEFAULT]` 加 `ignoreip`（B 机出口 + 管理出口）：
   旧客户端失败会 5s 重试，不白名单就会被自己的 jail 打进 1h 黑名单（表现是“突然连不上”）。
   `fail2ban-client reload` 后 `fail2ban-client get sshd ignoreip` 已包含这两个地址。
3. **安全组没动**：实测 22 / 8443 / **40010–40012** 本就放行（`Connection refused` 而非 timeout），
   20000（agent 端口）与 39999 被挡。`deploy/inventory.yml` 里 `security_group_open_ports: [22]`
   与实测不符，已按实测修正。

验证：`sshd -T -C user=xuzheng,addr=<B机出口>` → `passwordauthentication yes` + `gatewayports yes`；
`addr=任意其它 IP` → 密码 `no`、`gatewayports yes`；`user=tunnel` / `user=root` → 两项都 `no`。
旧客户端拉起后 A 上 `ss -ltn` 出现 `0.0.0.0:40010`（说明绑定地址已不再是回环），
`http://<A-IP>:40010/lsehr/index.html` = **200**、`/lsehr/` = 302
`Location: http://<A-IP>:40010/lsehr/index.html`（Host 是 IP 形式，不会被拦；Tomcat 生成的绝对地址正好可用，
不需要改写）；带域名 Host 仍是 403 拦截页。

回滚（备案接入通过后**立刻**做）：

```bash
sed -i '/^# --- 临时回退：旧版 SSH-Tunnel-Manager/,/^# --- 临时回退结束 ---/d' /etc/ssh/sshd_config
sshd -t && systemctl reload ssh && sshd -T | grep -E '^(passwordauthentication|gatewayports)'  # 期望都不包含 yes
# ignoreip 可保留（只放行两个固定 IP，无副作用）
# 安全组收掉 40010–40012；停旧客户端，启回 intranet-agent（20000 那条）
```

遗留风险：这段时间 `xuzheng`（在 `sudo` 组）重新有了密码面，虽然只对 B 机出口 IP 开放、
且有 fail2ban 白名单兜底，仍高于收口后的状态；`40010–40012` 对全网可达且无认证（旧架构遗留），
建议趁这次把安全组来源收窄到 B 机出口 IP。

## 2026-12-08（备案接入完成：443 直连 + DNS 迁回 DNSPod）

京东云备案接入通过：国内家宽对 `<A-IP>:8443` 带 SNI 的 TLS 握手 6/6 成功（0.10s），
此前按 SNI 重置的现象消失；80/443 也随备案放行。

改动：

1. 新增 `/opt/edge`（独立 compose，Caddy host 网络）作为统一入口：
   - 80 只做 301；443 按 Host 分发：裸域/`www` → `127.0.0.1:8081`（主页），
     另一个站点 → `127.0.0.1:8080`，`intranet` 与 `*.example.com` → `127.0.0.1:9000`（门户）。
   - 证书：Let's Encrypt 泛域名 `*.example.com` + 裸域，DNSPod DNS-01；
     `/etc/cron.d/edge-cert` 每日 04:17 跑 `/opt/edge/renew-cert.sh`（到期前 30 天才真正续）。
   - HTTP/3 关闭（`protocols h1 h2`），避免只放 TCP 时浏览器先试 QUIC 再回退。
2. DNS 从 Cloudflare 迁回 DNSPod（注册商处把 NS 改为 `sow/grasshopper.dnspod.net`）：
   DNSPod 里 `@`、`www`、`*` 三条 A 记录 → `<A-IP>`，TTL 600；注册局 RDAP 确认委派已生效。
3. 安全组：删除 `8443`、`40010-40012` 规则；停掉 `/opt/intranet-direct` 的 8443 网关。
4. 收掉备案期临时回退：删 `sshd_config` 的 `Match User xuzheng` 段（密码 + `GatewayPorts yes`）；
   `sshd -T` 为 `passwordauthentication no` / `gatewayports no`，agent 的 `127.0.0.1:20000` 正常。
5. 观察期结束后停 `cloudflared`（`docker compose -f /opt/opengym/docker-compose.yml stop cloudflared`）；
   配置和容器保留，`start` + NS 改回 Cloudflare 即可回滚。

验证：

- 4 个公共 DNS（8.8.8.8 / 223.5.5.5 / 119.29.29.29 / 114.114.114.114）均返回 `<A-IP>`；
- 直连：裸域 200、另一个站点 200、门户登录 200、站点子域 302、`www` 301，证书校验通过，
  TTFB 0.10–0.33s（Cloudflare 时期 1.4–3.8s）；
- `ss -ltn` 仅 80/443（+ 回环服务），公网扫描只剩 22/80/443。

回滚：腾讯云把 NS 改回 `beau.ns.cloudflare.com` / `irena.ns.cloudflare.com`，
`docker compose -f /opt/opengym/docker-compose.yml start cloudflared`；直连入口可保留或 `down`。

## 2026-12-08（三站点访问提速：门户侧 gzip + 静态缓存）

**症状**：三个站点都上线后，点开站点要十几秒。

**实测**（A 上直接 curl 隧道口 `127.0.0.1:2000x`，绕开门户）：

- 新建一条隧道连接 0.33–1.79 s；复用热连接 30–60 ms；
- 隧道吞吐 35–76 KB/s，三条并行合计只剩 30 KB/s（带宽/丢包受限）；
- A ↔ B 的 TCP：`minrtt` 27–48 ms、`rtt` 120–150 ms、重传 0.5–13%、`rcv_ooopack` 上千（严重乱序）；
- 元凶：`ext-all.js` 717 499 B 以 `Content-Type: application/octet-stream` 发出，Tomcat 的压缩
  白名单不含它 → 原样过隧道约 20 s；且上游统一 `Cache-Control: no-store`，浏览器每次刷新重下。

**改动**（门户代码，`internal/proxy/`）：

1. `compress.go`：上游没压的、按扩展名/MIME 判定可压的响应由门户 gzip（跳过已压缩、SSE、<1KB、
   `Range`）。`DisableCompression` 仍为 true，不替上游解压。
2. `cache.go`：GET 200、静态后缀/图片/字体、无 `Set-Cookie`、≤8 MB 的响应进程内缓存
   （`STATIC_CACHE_TTL`，默认 30m，0=关闭），并改写浏览器缓存头 + `ETag`/304。
   HTML、`Range`、非 GET 不缓存。

**部署**：本地 tar → `scp` 到 `/tmp` → 解到 `/opt/intranet-portal-src` →
`deploy/install.sh --src … --dir /opt/intranet-portal`（构建 + 重启 + 健康检查通过）。
部署前把旧镜像打了 `intranet-portal:pre-perf` 标签，回滚：
`docker tag intranet-portal:pre-perf ghcr.io/kotlinhero/intranet-portal:latest && docker compose up -d --force-recreate`。

**验证**（A 上）：`ext-all.js` 冷访 200 189 B（gzip）/热访 32 ms；css 热访 0.4–0.5 ms；
`If-None-Match` 回 304（0.4 ms）；三站点首页 200；`docker logs` 无 5xx、无反代失败；
容器内存 29 MB。公网经 Caddy 热访同一文件 0.6 s（199 644 B）。

### 补记：CI 部署被 sshd 丢连接（同一次上线时踩到）

PR #10 合并后 CI 的「推送到 A」失败（`exit 255`），A 上日志只有
`kex_exchange_identification: read: Connection reset by peer`。查 `journalctl -u ssh`：

- 24h 内 `MaxStartups throttling` **246 次**；失败时间点正是
  `drop connection ... past MaxStartups`（默认 `10:30:100`），
  同时刻管理口的一条 root 连接也被丢掉 → 不是密钥/安全组问题，是 22 端口被爆破把预认证槽位占满。
- `fail2ban` 已有 280 条封禁记录、当前 3 个在封，但突发仍会占满槽位。

处理（2026-12-08 20:49）：

1. 新增 `/etc/ssh/sshd_config.d/20-limits.conf`：
   `MaxStartups 100:30:300`、`LoginGraceTime 30`（纯密钥认证，30s 足够）；
   `sshd -t` 通过后 `systemctl reload ssh`，`sshd -T` 已确认生效。
2. `fail2ban` 的 `bantime` 1h → 1d（`findtime=10m` / `maxretry=5` 不变），`fail2ban-client reload` 已生效。
3. `gh run rerun --failed` 重跑：构建 + 健康检查通过，容器切到新镜像 `67516087a7df`，
   `deploy successful: 541afe8`。

遗留：22 仍对全网开放（`TODO #12`），根治要收窄安全组来源或换高位端口；
在那之前 `MaxStartups` 只是让正常连接不再被爆破流挤掉。

---

## 2026-12-14：上线 #16（站点级 CSP / 长缓存 / brotli），补一次部署失败

### 1. 合并与部署

- PR #16 合并为 `19414c8`（CI 的 vet/test/前端产物一致性全绿）。
- 合并后的自动部署**失败**：A 上 `RUN go mod download` 报
  `Get "https://proxy.golang.org/.../@v/v1.1.1.mod": dial tcp ...: i/o timeout`。
  原因：#16 引入首个第三方依赖（`github.com/andybalholm/brotli`），这一步第一次真的走网络，
  而官方 golang 镜像默认的 proxy 在国内不通。部署脚本已自动回滚，线上当时仍是旧镜像。
- 修复 PR #17（`80f391d`）：`Dockerfile` 固定
  `GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct`（`--build-arg GOPROXY=` 可覆盖），
  `go mod tidy` 去掉 `// indirect`。重跑部署成功：镜像 `3d40d1f2bef8`，容器 Recreate，
  健康检查通过，回滚点保留为 `intranet-portal:rollback`。

### 2. 站点级 CSP 上线（按站点开关，`internal/proxy/csp.go`）

- `phis`（HIS）：未配 CSP 时登录页 DCL **22.0 s** / load **23.2 s**，元凶是同步脚本
  `http://<内网>:9000/PASSTools/js/McLoader.js` 单条 20.8 s。配置后 DCL **2.8 s** /
  load **5.4 s**，登录、主菜单、门诊诊疗面板正常；被拦掉的**只有**这一条脚本。
- `jkgl`（健管）：3 条内网绝对地址（`192.168.2.77` 的 logo、`192.168.2.79:4420` 的 IM 头像与
  SignalR negotiate）改为浏览器直接拦截，不再发起请求。
- 两个站点用同一条策略（显式放行本机控件 `localhost:3000/8000/18000`），全文见 `docs/API.md`。
- **回退**：`PATCH /api/admin/sites/{slug}` 发 `{"csp": ""}`，即时生效、无需重启。

**待现场确认**：HIS 的打印/读卡/电子签名（`PASSTools` 控件被拦后是否仍可用）；健管的 IM 与
头像（预期不可用，院内访问也一样）。

### 3. 实测（2026-12-14，公网 → Caddy → 门户 → 隧道）

| 场景 | 结果 |
|---|---|
| 体检 `cytj` 登录页 | 1.8 s / 512 KB（与 #15 基线一致） |
| 健管 `jkgl` 登录页（冷 / 热） | 9.4 s / 3.2 MB → 0.4 s / 6 KB |
| 健管 首页重载 | 1.3 s（内网地址被拦后不再挂 20 s） |
| HIS `phis` 登录页（CSP 关 / 开） | DCL 22.0 s → 2.8 s；load 23.2 s → 5.4 s |
| 缓存头 | `?v=<hash>` → `private, max-age=604800`；普通静态 → `max-age=1800`；`?v=1` 不误判 |

结论：消掉 20 秒级挂起的是 **CSP**；缓存只让重复访问变快；门户侧 brotli 因 agent 侧已 gzip
基本不再触发。剩余最大项是图片字节（健管 3.0 MB PNG、HIS 336 KB `bg@2x.png`）。

