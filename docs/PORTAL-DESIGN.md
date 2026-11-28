> 说明：本文中的 IP / 域名 / 隧道 ID / 站点名均为**脱敏占位**（`203.0.113.0/24`、`198.51.100.0/24` 是 RFC 5737 文档专用地址段，`example.com` 是保留域名）。
> 真实值不进仓库：见 `deploy/inventory.example.yml`。

# 导航门户方案（可行，但有三个前置条件）

> 需求：公网服务器 A 已有域名。B（Win7 台式机）上的工具把内网网站**注册**到 A；A 上有一个**导航页**，点一下就能访问内网网站，取代现在"把 IP:端口 换成 A 的 IP:端口"的用法。
> 结论：**技术上完全可行，而且这是本案最合理的产品化方向**。但它不是"加一个网页"这么简单——必须同时做子域路由、统一认证、状态探测三件事，否则会变成"给内网资产做了个公开目录"。

---

## 1. 可行性结论

| 问题 | 回答 |
|------|------|
| 能不能做？ | ✅ 能。A 是 Linux 云端，Caddy + 小后端即可；B 侧仍用 SSH `-R` 把内网端口投到 A 的回环，Caddy 按子域反代过去。 |
| 好不好？ | ✅ 明显好于"记 IP:端口"。用户只记一个域名；加网站不用再改浏览器书签；可以显示"在线/离线"。 |
| 有没有坑？ | ⚠️ 四个（对 `demo` 实测后新增一个最硬的）：**⓪ 域名指向大陆服务器必须 ICP 备案，否则请求直接被云厂商拦截（见 §10.1）**；① 老内网应用用 Host 头生成绝对跳转，必须做 Location 重写；② 门户会把内网资产"编目"，必须配认证；③ 注册通道是新的攻击面，必须走 SSH 而不是公网 API。 |

---

## 2. 整体结构

```
                     使用者（1–2 人）
                            │ https://nav.example.com  ← 导航页（登录后可见）
                            │ https://oa.example.com   ← 点卡片直接进
                            ▼
        ┌───────────────────────────────────────────┐
        │ A 云端（域名 *.example.com → A）           │
        │  Caddy  443                                │
        │   ├ forward_auth → portal:9000（统一登录） │
        │   ├ nav.example.com  → 导航页 + 状态       │
        │   └ oa.example.com   → 127.0.0.1:20011     │
        │  portal（小服务）                          │
        │   ├ 读 /etc/tunnel/sites.d/*.json          │
        │   └ 用 TCP connect 探 127.0.0.1:<port> 判在线│
        └───────────────────────────────────────────┘
                            ▲  ssh -R 127.0.0.1:20011:192.168.1.10:8080
                            │  （仅回环，不开公网端口）
                            │  ssh 控制面：注册/注销（forced command）
        ┌───────────────────────────────────────────┐
        │ B 台式机（Win7）：tunnel agent（服务）     │
        │  · 维持一条 ssh 连接，挂 N 个 -R           │
        │  · 增删网站时：重连 + 调 A 上的注册 CLI    │
        └───────────────────────────────────────────┘
```

**关键点：数据面和控制面都走 SSH。**

- 数据面：`ssh -N -R 127.0.0.1:<port>:<内网host:port> ...`（**永远只绑 A 的回环**，`GatewayPorts no`）。
- 控制面：`ssh tunnel-cli@A 'tunnel-register --slug oa --port 20011 --name "OA 系统"'`（专用密钥 + `command=` 强制命令）。
- **不在互联网上新增任何 API 端口**。注册这件事本来就需要双向通信，而 SSH 连接已经存在——没必要为此再开一个 `/api/register`。

---

## 3. 注册流程（端到端）

1. 用户在 B 的工具里填：名称 `OA 系统`、别名 `oa`、内网地址 `192.168.1.10:8080`。
2. 工具分配一个**确定性的本地端口**：`20011 = 20000 + hash("oa") % 10000`（稳定、可复现、避免冲突）。
3. 工具确保隧道包含该转发（新增 `-R` 后重连一次，约 1 秒中断）。
4. 工具调用注册：
   ```
   ssh -i id_cli -o BatchMode=yes tunnel-cli@A \
       'tunnel-register --slug oa --name "OA 系统" --port 20011'
   ```
5. A 上的 `tunnel-register`（十几行 shell/Go 都行）：
   - 校验 `slug ^[a-z0-9-]{1,20}$`、`port ∈ [20000,29999]`（**这个区间以外一律拒绝**，防止被当成端口转发器去打 A 自己的服务）；
   - 写 `/etc/tunnel/sites.d/oa.json`；
   - 渲染 Caddy 片段 → `caddy reload`（原子生效，不断其它站）。
6. 导航页立刻出现卡片，**在线状态由 A 侧探活得出**（`TCP connect 127.0.0.1:20011` 成功=绿），不需要 B 心跳——真值来自监听端口本身。

删除站点 = `tunnel-unregister --slug oa` + 重连隧道。

**若走 Cloudflare Tunnel（已确认你已有）：注册不用 SSH forced command，直接调 Cloudflare API 更简单。**

- 远端托管的 tunnel 支持通过 API 改 ingress 而不重启 `cloudflared`（热生效、可审计、可回滚）：
  `PUT /accounts/{account_id}/cfd_tunnel/{tunnel_id}/configurations`（提交完整 ingress 数组）；
- DNS 用同一个 API 新建/改 `CNAME <slug>.example.com → <tunnel_id>.cfargotunnel.com`（`proxied: true`）；
- 可选：同时建 Access application（或用一个 `*.example.com` 通配应用 + 两条 Allow 邮箱规则）；
- Token 只需两三项权限：`Account → Cloudflare Tunnel: Edit`、`Zone → DNS: Edit`、`Account → Access: Apps and Policies: Edit`。

代价：多一个“公网 API + token”要保管（但比在 A 上开一个注册 API 安全得多）。若不想碰 API，就保留 SSH 控制面——**两者选一，不要同时搞**。

**`authorized_keys` 用两把钥匙，权限分开：**

```
# 数据面：只能监听 A 的回环端口
restrict,permitlisten="127.0.0.1:*",no-pty,no-agent-forwarding,no-x11-forwarding ssh-ed25519 AAAA... tunnel-data
# 控制面：只能跑注册命令
restrict,command="/usr/local/bin/tunnel-cli",no-port-forwarding,no-pty ssh-ed25519 AAAA... tunnel-cli
```

---

## 4. A 侧配置骨架

**DNS**：`*.example.com A <A的IP>`（通配）+ `example.com A <A的IP>`。

**Caddy（2.8+）**

```caddyfile
{
    # 1–2 人，用 Basic 就够；要好看的登录页再上 oauth2-proxy/GitHub SSO
    # 通配证书需要 DNS-01：用带 cloudflare/alidns 插件的 Caddy 构建
}

# 统一登录：一次登录，所有子域共享 Cookie
(auth) {
    forward_auth 127.0.0.1:9000 {
        uri /verify
        copy_headers X-Auth-User
    }
}

nav.example.com {
    import auth
    reverse_proxy 127.0.0.1:9000       # 导航页后端
}

oa.example.com {
    import auth
    reverse_proxy 127.0.0.1:20011 {
        header_up Host {http.request.host}
        header_up X-Forwarded-Proto {scheme}
    }
}
```

> 也可以让 portal 直接生成 Caddy 配置片段（`sites.d/*.caddy` + `import sites.d/*.caddy`），注册时只写文件不 reload——Caddy 的 `import` 是启动时展开的，所以还是要 reload；`caddy reload` 是零停机热替换，1–2 人无感。

**portal（建议 100 行左右的小服务）**

- `GET /` 渲染卡片：名称、别名、`https://<slug>.example.com`、在线/离线、最后探测时间。
- `GET /verify`：校验会话 Cookie（给 Caddy 的 `forward_auth` 用）。
- `GET /api/sites`：给前端刷新状态（可选，服务端渲染更省事）。
- 探测：每 10s 对每个站点 `connect 127.0.0.1:<port>`，超时 1s。

---

## 5. 三个必须一起做的前置条件

### ① 子域路由，**不要**路径前缀

`example.com/oa/` 这种反代十有八九会把应用搞坏（应用内的绝对路径 `/static/...`、`window.location`、Cookie 的 path 都会错位）。**一站点一子域**是唯一稳的做法。

### ② 认证必须和导航同时上线

现在的痛点是"内网网站裸奔公网"，导航页只解决"好用"，不解决"安全"。加了导航页之后，内网资产从"需要猜端口"变成"有一份目录"，**暴露更容易被发现**。所以：

- 每一条子域路由都要 `forward_auth`（或 `basic_auth`），不能只保护导航页；
- A 的防火墙只开 22/443，`sshd` 加 `fail2ban`；
- 可选：域名挂在 Cloudflare（只做 DNS/代理，不用 cloudflared），免费拿到 WAF、隐藏源站 IP、防扫描。A 是 Linux，不受 Win7 约束。

### ③ 反代对老应用的兼容风险，要**先逐站点验证**

内网网站如果是老系统（OA/ERP/监控面板），常见问题：

| 现象 | 原因 | 对策 |
|------|------|------|
| 登录后跳回 `http://192.168.1.10:8080/...` | 应用按内网地址生成绝对 URL | Caddy `header_up Host` 透传 + `X-Forwarded-*`；部分应用需 `rewrite` 或改应用配置；有些无解 |
| 静态资源 404 | 同上（绝对路径） | 同上 |
| Cookie 域不匹配 | `Domain=192.168.1.10` | 应用侧改配置，或 Caddy `header_down Set-Cookie` 重写 |
| WebSocket 连不上 | 反代未放行 Upgrade | Caddy 默认支持，无需额外配置 |
| 内网站点是 HTTPS 自签 | 上游证书校验失败 | `transport http { tls_insecure_skip_verify }`（仅 B 侧内网，可接受） |

**结论：注册前先做一次"代理自检"**——工具或门户发起一次 `GET /` 抓页面，检查返回的 HTML/跳转里有没有写死 `http://<内网IP>`。有的话在卡片上标"⚠ 可能不兼容，建议用直连模式"，并保留 SOCKS 直连作为兜底（见 §7）。

---

## 6. 对 B 侧工具（也就是要重写的那个）的要求

这个方向其实是**把工具从"控制台"改成"注册代理（agent）"**，范围反而更清晰：

1. **服务形态**：开机自启、无界面、崩溃自启（Win7 计划任务或 Windows 服务）。
2. **数据面**：维护一条 ssh 连接，按站点列表挂 N 个 `-R`（端口由 slug 决定，持久化在 config 里）。
3. **控制面**：站点增删 → 重连 + 调用 `tunnel-register/unregister`。
4. **GUI**：可选，只剩"站点列表 + 在线状态 + 一键测试"。**导航页接管了原来的仪表盘**。
5. 密钥认证、DPAPI 存私钥口令（可选）、日志轮转——上一版 `REWRITE-PLAN.md` 的设计照样适用，但**代码量比现在的 CRUD 版本小**。

---

## 7. 可选增强（按性价比排序）

| 增强 | 成本 | 收益 |
|------|------|------|
| 卡片显示"在线/离线 + 最后探测时间" | 低 | 出问题第一时间可见 |
| 卡片显示"最近访问"、搜索/分组 | 低 | 网站多了以后好用 |
| 反向代理自检（§5③）+ "不兼容则给直连链接" | 中 | 避免"点开一片白"的信任危机 |
| 兜底：**SOCKS5 直连模式**（B 上 microsocks + `-R`，使用者 `-L` 或浏览器代理），导航页里给已登录用户一个"直连入口" | 中 | 老应用 100% 可用，不改应用配置 |
| 单点登录（oauth2-proxy + GitHub/企业微信） | 中 | 多子域只登录一次 |
| 原生 Windows 服务（无需 nssm） | 低 | 部署更干净 |
| 站点访问审计日志（谁在什么时候访问了哪个站） | 低 | 出问题能溯源 |

---

## 8. 风险清单

| 风险 | 说明 | 对策 |
|------|------|------|
| **门户成为单点** | portal 挂了 → `forward_auth` 全挂 | portal 无状态、systemd 自动重启；`forward_auth` 加短超时；关键站点（1–2 人）可临时降级为 `basic_auth` |
| **注册通道被滥用 / SSRF** | 控制面能指定端口，若校验不严可被当作跳板 | 端口区间白名单 `[20000,29999]`、slug 白名单、`command=` 强制命令、`no-port-forwarding` |
| **老应用被反代搞坏** | 见 §5③ | 逐站点验证 + SOCKS 兜底 |
| **A 上端口冲撞** | 两个站点 hash 到同一端口 | 注册时 A 侧检查 `/etc/tunnel/sites.d` 是否已占用，冲突则顺延并在返回里告知 |
| **证书** | 通配证书需要 DNS-01 + 对应插件 | 也可以让 Caddy 逐子域 HTTP-01 自动签发（站点少，够用） |
| **B 断线时导航仍在** | 卡片显示在线但打不开 | 在线状态用 A 侧真实探活，不用 B 心跳 |
| **Win7 侧的 SSH 版本** | Git Bash 的 OpenSSH 支持 `-R` 多路、`BatchMode`、`ExitOnForwardFailure`；**不支持**可靠的控制套接字（`-O forward` 动态加转发） | 增删站点时**重连一次**（1 秒中断），不要指望动态加转发 |

---

## 9. 落地顺序（见 §10.1 的备案前提，先定路线再动手）

1. **A 上先手搭**：通配 DNS → Caddy（含 `forward_auth`/`basic_auth`）→ 手工写一条 `oa.example.com → 127.0.0.1:20011` → 在 B 上手工跑 `ssh -R 127.0.0.1:20011:192.168.1.10:8080`。**先验证 §5③ 的兼容性**（这一步决定方案能不能成立）。
2. 加 portal（导航页 + 探活 + 登录）。
3. 加 `tunnel-register/unregister` + 两把受限密钥。
4. 最后才是 B 侧 agent（服务化、增删站点、调用注册命令）。GUI 最后做。
5. 兜底：把 SOCKS 直连做进 agent，导航页给"直连入口"。

**第 1 步之前不要写 B 侧的任何代码**——如果老应用扛不住反代，整个导航方案要改成"SOCKS + 书签页"，那 B 侧的设计完全不同。

---

## 10. 实测记录：`demo`（某内网业务系统）

对象的现状：`http://203.0.113.10:40010/demo/index.html`，Tomcat（`Apache-Coyote/1.1`），2021 年的老系统，`*.jsc` 混淆脚本。以下结论是 2026-11-28 直接探测得出的。

### 10.1 域名 + 云厂商备案拦截（已确认：`example.com` 已备案且已用 Cloudflare Tunnel，问题可绕过）

用**域名形式的 Host** 直连 A 的隧道端口时，返回的不是网站，而是：

```
HTTP/1.1 403 Forbidden
Server: <provider-gateway>
<title>网页禁止访问</title>
<script>... mainFrame.src = "https://illegalitydomain.cloudprovider.com" ...</script>
```

`illegalitydomain.cloudprovider.com` 是**云厂商“未备案域名/未接入域名”拦截页**。实测矩阵：

| 请求的 Host | 结果 |
|---|---|
| `203.0.113.10:40010` / `203.0.113.10` / `127.0.0.1:40010` / `192.168.1.10:8080` / `8.8.8.8:40010` | **200** |
| `example.com` / `foo.com` / `foo.tech` / `foo.cn` / `example.com` / `demo.example.com` | **403（拦截）** |
| `foo.local` / `demo` / `a.b.c.d` | 200（不含可识别 TLD） |

注意这是**接入备案**层面的拦截：域名整体已备案，但该域名没有在云厂商做“接入”，所以从这个 IP 入站时被拦。

**关键结论：走 Cloudflare Tunnel 就完全绕过了这一层**——tunnel 的流量是 `cloudflared` 从 A **出站**建立的，请求落到 `127.0.0.1:<port>`，根本不经过云厂商的入站边缘，因此：

- Host 可以就是 `demo.example.com`，**不再需要把 Host 归一化成 IP**；
- A 可以不开 80/443，也不用申请/续证书；
- 反代链路上少一层 nginx（见 §10.2 的修正）。

当前实测状态（2026-11-28）：

| 检查 | 结果 | 含义 |
|---|---|---|
| `https://example.com/` | 200，`Server: cloudflare` | apex 已通 |
| `https://www.example.com/` | 301 | 正常 |
| `https://demo.example.com/` | **521** | 通配 `*` 记录存在，但它指向的源站连不上 |
| `https://zzz-random-9182.example.com/` | **521** | 确认是通配记录，而不是为 demo 单独建的 |
| A 的 80 / 443 | 关闭 | 通配记录很可能指向 A 的 IP → 所以 521 |

所以要做的是：**把通配（或逐站点）记录改成指向 tunnel 的 CNAME，并在该 tunnel 里加 ingress → `http://127.0.0.1:40010`**，而不是去解决备案。

### 10.2 老应用会拿 Host 头生成绝对跳转（走 tunnel 则不用改写）

```
GET /demo/  →  302  Location: http://203.0.113.10:40010/demo/index.html
```

`Location` 里的主机名正是**请求时的 Host**。两种走法的结论不同：

- **走 Cloudflare Tunnel（推荐）**：origin 收到的 Host 就是 `demo.example.com`（cloudflared 默认透传），Tomcat 生成的 302 也就是 `http://demo.example.com/demo/index.html` —— 域名正确，唯一瑕疵是 `http://` 前缀，用 Cloudflare 的 **Always Use HTTPS** 兜住即可（多一跳，1–2 人无感）。**不需要 nginx，也不需要 `proxy_redirect`。**
- **必须保留“公网 IP:端口”直连（如中途要调试）**：Host 只能传 IP 形式（否则被云厂商拦 403），于是必须把回程 `Location` 改回域名 —— 这时才需要 nginx 的 `proxy_redirect`（Caddy 的 `header_down` 不支持正则，需 `replace-response` 插件）。配置见 §10.4。

### 10.3 页面本身是相对路径（好消息）

- `index.html` 里所有 css/js/img 都是相对路径（`resources/chis/...`），无绝对地址、无内网 IP；
- 框架脚本 `boot.jsc` 用 `window.location.pathname` 计算根路径，**没有硬编码 context path 或主机名**；
- 因此**子域反代本身不会搞坏这个站点**，风险只在 Host/Location 上。

注意入口是 **context path `/demo/`**（不是根路径），建议**保留前缀**，不要剥掉：卡片链接写 `https://demo.example.com/demo/index.html`，再给根路径一个 302 到入口。

### 10.4 A 侧配置（两种口径）

**口径一：走 Cloudflare Tunnel（推荐，无需 nginx）**

```yaml
# ~/.cloudflared/config.yml（或 dashboard 里的 remotely-managed 配置）
tunnel: <tunnel-id>
credentials-file: /root/.cloudflared/<tunnel-id>.json
ingress:
  - hostname: demo.example.com
    service: http://127.0.0.1:40010     # 就是 ssh -R 监听的本地端口
  - hostname: nav.example.com
    service: http://127.0.0.1:9000      # 导航页
  - service: http_status:404
```

DNS 侧：`*.example.com` 改为指向该 tunnel 的 CNAME（`<tunnel-id>.cfargotunnel.com`，代理开启），把现在导致 521 的那条 A 记录换掉。

配套改动（同一件小事，收益很大）：**A 上关掉隧道端口的公网暴露**（现在是 `GatewayPorts yes` 导致 `0.0.0.0:40010`）：

```
# /etc/ssh/sshd_config
GatewayPorts no          # 远程转发只能绑回环
```

或更精确：B 侧命令改成 `-R 127.0.0.1:40010:192.168.1.10:8080`。改完 `ss -ltn` 应只看到 `127.0.0.1:40010`。

**口径二：保留公网 IP:端口 直连（仅调试用，需 nginx 做 Host/Location 归化）**

```nginx
# 只监听回环：对外由 Cloudflare Tunnel / Cloudflare 代理接进来
server {
    listen 127.0.0.1:8080;
    server_name demo.example.com;

    # ① 上游 Host 归一化成 IP 形式（否则云厂商入站拦截 403）
    proxy_set_header Host 203.0.113.10:40010;
    proxy_set_header X-Forwarded-Proto https;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;

    # ② 回程 Location 换回公开域名
    proxy_redirect http://203.0.113.10:40010/ https://demo.example.com/;

    location /demo/ { proxy_pass http://127.0.0.1:40010; }
    location = /     { return 302 /demo/index.html; }
}
```

站点元数据里要给注册系统多存两个字段：**`upstream_host_header`**（口径二才用）和 **`entry_path`**（如 `/demo/index.html`）——不同站点的这两项很可能不同。

### 10.5 安全提醒（比导航页更紧急）

这个地址现在是**公网可直接打开、零认证**的医院信息系统登录页（基层卫生健康信息系统）。加导航页不会让它更安全，反而会因为"编目"更容易被发现。1–2 个用户的场景，**Cloudflare Access（免费 ≤50 用户，邮箱 OTP / Google 登录）是性价比最高的做法**：把 `*.example.com` 整体套在 Access 后面，不做任何代码改动就同时解决了门户认证与站点认证。

### 10.6 还需要确认的一点（决定易用性上限）

`index.html` 里有"插件下载"链接（`html/plugAssistant.html` 实测 **404**）。这类 2021 年的医疗系统常依赖 **IE 内核 / ActiveX 客户端插件**（读卡器、电子签名等）。若确实需要插件：

- 现代浏览器（含 Edge）可能直接不可用，导航页再漂亮也白搭；
- 插件自身若写死了内网 IP，反代/子域方式会失败，只能走 **SOCKS 直连模式**（见 §7 兜底）。

**建议先拿一个真实账号在目标浏览器里走完"登录 → 进业务页 → 用一次核心功能"再定方案。**
