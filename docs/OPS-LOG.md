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
