# API

门户对外的 HTTP 接口。**契约以本文档为准**，agent 侧按此实现。

- 门户自身域名：`intranet.example.com`
- 认证（2026-11-29 起）：门户密码登录（会话 Cookie）；`/healthz` 与 `/api/agent/*` 豁免。
  agent 仍必须带 `X-Agent-Token`，可选再叠加 Cloudflare Access Service Token。
- 所有响应都是 `application/json; charset=utf-8`。

## 登录（门户与所有站点子域共用）

除 `GET /healthz`、`/api/agent/*`（AGENT_TOKEN）外，所有请求都需要会话 Cookie。
`/api/admin/*` 接受**登录会话或 `X-Admin-Token`**（脚本用后者，网页用前者）。
`/agent`、`/agent/download`、`/api/agents` 也需要会话 —— 它们**不**在豁免之列。

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/login?next=...` | 登录页；`next` 只接受站内路径或 `*.<base-domain>` 的绝对地址 |
| `POST` | `/login` | 表单 `password` + `next`；成功 302 + `Set-Cookie`，失败 401，限速时 429 |
| `GET` | `/logout` | 清除会话，302 到 `/login` |

- Cookie：`intranet_portal_session`，`HttpOnly` / `Secure` / `SameSite=Lax`，`Domain=.<base-domain>`，默认 7 天。
- 未登录：门户页面和站点子域 → 302 到登录页；门户 `/api/*` → 401 JSON。
- 同一 IP 15 分钟内失败 5 次 → 封 15 分钟；改 `PORTAL_PASSWORD` 或 `SESSION_SECRET` 会让所有会话失效。
- 管理接口：登录会话即可（网页里不再有「管理令牌」输入框）；`X-Admin-Token` 仍可供脚本使用。
  会话方式的**写请求**会校验同源（`Sec-Fetch-Site` / `Origin`），跨源返回 **403**。

## 已实现（M0）

### `GET /healthz`

供容器 HEALTHCHECK 使用（distroless 无 curl）。注意请求需带 `Host: intranet.example.com`。

```json
{ "status": "ok", "version": "0.1.0-m0", "sites": 3, "enabled": 2 }
```

### `GET /api/sites`

导航页数据源。状态来自 portal 侧的 TCP 探活（真值，不是 agent 自报）。

```json
{
  "portal": { "host": "intranet.example.com", "version": "0.1.0-m0", "base": "example.com" },
  "generatedAt": "2026-11-28T19:35:56+08:00",
  "sites": [
    {
      "slug": "demo",
      "name": "某内网业务系统",
      "url": "https://demo.example.com",
      "entryUrl": "https://demo.example.com/demo/index.html",
      "agentId": "site-a",
      "enabled": true,
      "status": { "up": true, "latencyMs": 0, "checkedAt": "2026-11-28T19:35:56+08:00" }
    }
  ]
}
```

### `GET /agent`（部署页，需要登录会话）

服务端渲染的 HTML（无前端依赖）。列出每个架构的最新 agent、大小、sha256、下载链接，
以及已登记站点机的在线状态；`AGENT_TOKEN` 折叠展示（未配置时不显示该区块）。

每台 agent 还会显示 `arch` 与版本，并和该架构的最新产物比较：落后的行有「立即更新」按钮，
已下发但还没完成的行显示「已请求 · x 分钟前」和「取消」。按钮是普通表单：

```
POST /agent/update            （application/x-www-form-urlencoded）
agentId=a1b2c3d4&action=update|cancel
```

- 需要登录会话；写请求校验同源（`Origin` 的 Host 必须是门户域名、`Sec-Fetch-Site` 必须
  same-origin/none/缺失），否则 **403**；
- 成功 → **303** 到 `/agent?m=queued|cancelled`；未知 agent → `m=unknown`；
- 写审计：`agent.update.request` / `agent.update.cancel`（`slug` 字段是 agentId）。

请求落盘在 `<DATA_DIR>/agent_updates.json`，门户重启不丢；默认 2 小时未完成视为超时。
实际下发发生在 agent 下一次 `GET /api/agent/desired`（长轮询上限 25 秒）：门户按它的
`arch` 选包，并在 `agent` 块里带 `force: true`。

未登录访问 → 302 到 `/login?next=/agent`（**不是**豁免路径）。

### `GET /agent/download?arch=386|amd64|arm64`（需要登录会话）

直接下发 `AGENT_DIST_DIR` 里该架构最新的 exe（`http.ServeFile`，支持 Range）。

| 情况 | 响应 |
|---|---|
| 正常 | 200，`Content-Disposition: attachment; filename="intranet-agent-<版本>-windows-<arch>.exe"`，带 `X-Checksum-SHA256` / `X-Agent-Version` / `Cache-Control: no-store` |
| `arch` 非法 | 按 `amd64` 处理（与 `/api/agent/v1/*` 一致） |
| 没有该架构的产物 | 404 |
| 没有配置 `AGENT_DIST_DIR` | 404 |

### `GET /api/agents`（需要登录会话）

站点机在线状态，供导航页顶部显示。心跳由 agent 每 15 秒 `POST /api/agent/status` 上报，
**超过 60 秒没心跳即 `online=false`**；只登记过、从未心跳的 agent 也会列出来（`online=false`，无 `lastSeen`）。

```json
{
  "generatedAt": "2026-11-30T10:00:00+08:00",
  "agents": [
    {
      "agentId": "a1b2c3d4",
      "label": "B-PC",
      "version": "0.4.0",
      "arch": "amd64",
      "archKnown": true,
      "latestVersion": "0.4.9",
      "outdated": true,
      "online": true,
      "sshOk": true,
      "lastSeen": "2026-11-30T09:59:53+08:00",
      "remote": "203.0.113.9",
      "sites": [{ "slug": "demo", "state": "running" }],
      "pendingUpdate": false,
      "canUpdate": true
    }
  ]
}
```

### 管理接口（M1，登录会话或 `X-Admin-Token`）

凭据满足其一即可：

1. **登录会话**（网页默认）：浏览器带 `intranet_portal_session` Cookie 即可，无需令牌；
   写请求（POST/PATCH/DELETE）额外校验同源 —— `Sec-Fetch-Site` 必须是 `same-origin`/`none`
   或缺失，且 `Origin` 的 Host 必须是门户域名，否则 **403**。
2. **`X-Admin-Token`**（脚本）：与会话等价，且不受同源校验约束（没有 Cookie 就没有 CSRF 面）。

`ADMIN_TOKEN` 为空**且**密码登录没启用时，整组接口返回 **503**（fail-closed）；
凭据不对返回 **401**；agentId 冲突返回 **409**。

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/api/admin/session` | 校验凭据；返回 `revision` 与当前操作者。网页用它判断"我能不能改站点" |
| `GET` | `/api/admin/sites` | **完整**记录（含 `target`/`localPort`），供编辑表单预填 |
| `POST` | `/api/admin/sites` | 新增站点 |
| `PATCH` | `/api/admin/sites/{slug}` | 改 name/target/entryPath/csp/agentId/enabled（**slug 不可改**） |
| `DELETE` | `/api/admin/sites/{slug}` | 删除站点 |
| `GET` | `/api/admin/audit?limit=100` | 最近的变更记录（JSONL 尾部） |

新增示例：

```http
POST /api/admin/sites
X-Admin-Token: ******
Content-Type: application/json

{ "slug": "demo", "name": "某内网业务系统",
  "target": "192.168.1.10:8080", "entryPath": "/demo/index.html",
  "csp": "script-src 'self' 'unsafe-inline' http://localhost:18000; img-src 'self' data: blob:" }
```

```json
{ "revision": 7,
  "site": { "slug": "demo", "name": "某内网业务系统",
            "target": "192.168.1.10:8080", "entryPath": "/demo/index.html",
            "localPort": 20000, "agentId": "", "enabled": true } }
```

约束（违反返回 400/409）：

- `slug`：`^[a-z0-9](?:[a-z0-9-]{0,18}[a-z0-9])?$`，唯一；
- `target`：只允许内网地址（RFC1918 / CGNAT / IPv6 ULA）；拒绝回环、链路本地（含
  `169.254.169.254` 元数据地址）、组播、公网地址、`localhost`；
- `localPort`：缺省自动从 20000 起挑第一个空闲端口；也可显式指定（必须在区间内且不冲突）；
 - `csp`：站点级 `Content-Security-Policy`，只作用于该站点的 **HTML** 响应；不能含换行（头注入），
   长度上限 4096 字节；留空=不下发（默认关闭）。
- 每次写操作 `revision` +1 —— M2 的 agent 用它做长轮询比对。

### 站点级 CSP（`csp`）

老系统常把内网服务器写成绝对 URL（图片、同步 `<script>`、SignalR 协商地址）。门户只改写
`Location`，正文原样交给浏览器 —— 访问者不在那个网段时会一直等到 TCP 超时（实测 20 秒级），
挂在同步脚本上时还会阻塞解析、整页白屏。

`csp` 让门户给该站点的 HTML 响应**追加**一条 `Content-Security-Policy`，在请求发出前就拦掉。
用追加而不是覆盖：多条 CSP 浏览器取交集，上游自己下发的策略不受影响。

示例（老 ExtJS 系统 + 本机 C-Lodop 打印插件）：

```
script-src 'self' 'unsafe-inline' 'unsafe-eval' http://localhost:8000 http://localhost:18000;
img-src 'self' data: blob:; connect-src 'self'
```

注意：只写你确定要约束的指令（没写 `default-src` 就不会限制脚本/样式）；本机插件、CDN 这类
**需要保留**的外部来源必须显式放行，否则会表现为「功能静默失效」。

#### 线上策略样例（2026-12-14，HIS / 健管）

HIS 登录页原本要 22.0 s，元凶是一条**同步**脚本 `http://<内网>:9000/PASSTools/js/McLoader.js`
（单条 20.8 s）。配上下面这条后 DCL 22.0 s → 2.8 s、load 23.2 s → 5.4 s，登录、主菜单、
门诊诊疗面板都正常：

```
default-src 'self';
script-src 'self' 'unsafe-inline' 'unsafe-eval' http://localhost:3000 http://localhost:8000 http://localhost:18000;
style-src 'self' 'unsafe-inline';
img-src 'self' data: blob: http://localhost:3000 http://localhost:8000 http://localhost:18000;
font-src 'self' data:;
connect-src 'self' http://localhost:3000 http://localhost:8000 http://localhost:18000;
frame-src 'self' http://localhost:3000 http://localhost:8000 http://localhost:18000;
base-uri 'self'
```

（实际下发是一条用 `; ` 连接的单行；CSP 里不能有换行，接口会以 400 拒绝。）

- 写了 `default-src 'self'` 之后**没列出的指令都会回落到它**，所以 `img-src`/`connect-src`/
  `frame-src` 要么显式放行，要么就接受被拦；只关心某一类时可以不写 `default-src`。
- `'unsafe-inline'`/`'unsafe-eval'` 是 ExtJS 3 这类老前端的必需品，别省。
- 放行 `localhost:3000/8000/18000` 是给本机控件（C-Lodop 打印、读卡/签名服务）留门；
  控件没装时表现为连接拒绝（`responseStatus=0`），那不是 CSP 拦的。
- 代价是「内网地址上的功能在浏览器里直接消失」：健管的 IM 头像/SignalR negotiate 就是这样
  没的（院内访问也一样）。这类站点要么接受这个回退，要么不配，改走别的修法。
- 回退：把 `csp` 置空（`PATCH {"csp": ""}`）即恢复原状，不用重启。

审计：每次变更追加一行 JSONL 到 `data/audit.log`，`actor` 取
`Cf-Access-Authenticated-User-Email`（取不到记 `unknown`）。

### `GET /api/agent/desired`（M2，已实现，需 `X-Agent-Token`）

agent 轮询/长轮询的期望状态。

```json
{
  "revision": 12,
  "uplink": { "host": "203.0.113.10", "port": 22, "user": "tunnel",
              "hostKeys": ["ssh-ed25519 AAAA… comment"] },
  "sites": [
    { "slug": "demo", "name": "某内网业务系统",
      "localPort": 20011, "target": "192.168.1.10:8080", "entryPath": "/demo/index.html" }
  ],
  "agent": { "targetVersion": "latest", "minSupported": "0.2.0",
             "downloadPath": "/api/agent/v1/binary?arch=amd64", "sha256": "…" }
}
```

参数：

| 参数 | 说明 |
|---|---|
| `revision` | 上次拿到的清单版本，用于长轮询比对 |
| `wait` | 长轮询挂起上限（服务端封顶 25s）；不带则立即返回 |
| `arch` | `386`/`amd64`/`arm64`，决定下发哪个更新包；缺省 `amd64` |
| `agentId` | 本机 ID。门户靠它把「网页手动更新」只发给这台机器；旧版 agent 不带，见下 |

**长轮询**：带 `?revision=N&wait=25s`。若清单 revision 仍等于 N，服务端挂起到变更或超时
（超时上限由 `--long-poll` 控制，默认 25s）。网页上一改清单，长轮询立即返回，
隧道启动延迟从 30s 降到 <1s。

只下发 `enabled: true` 的站点；`localPort` 由 portal 分配，agent 只负责在 A 上绑这个端口。

`uplink.hostKeys` 是 A 的 SSH host key（来自 `UPLINK_HOST_KEYS` / `data/uplink_host_keys`），
agent 写进 `known_hosts` 后严格校验；为空时 agent 首次连接按 TOFU 记录。老 agent 会忽略该字段。

`?arch=386|amd64` 决定自动更新下发哪个架构；不传默认 `amd64`（32 位 agent 必须带 `arch=386`）。

**手动更新（`force`）**：运维在 `/agent` 页点「立即更新」后，门户为这台 agent 存一条请求；
它下次来 `desired` 时，`agent` 块里多一个 `"force": true`，agent 应**跳过维护窗口**立即执行。

- 只发给请求里 `agentId` 命中的那台；旧版 agent 不带 `agentId` 时，如果全站只剩一台
  agent 没上报 `arch`，门户会把这次请求认领给它（架构取自本次的 `arch` 参数）；
  多台都未知时**不发**（宁可等，也不能把 386 机器刷成 amd64 —— 装错的 exe 起不来，
  agent 里的回滚逻辑也就永远跑不到）。
- 只按已上报的 `arch` 选包；完成判据是 agent 下一次 `status` 的 `agentVersion` ≥
  `targetVersion`，门户随即删掉请求。
- **失败退避**：同一请求最多下发 3 次，两次之间至少隔 10 分钟（下载失败时 agent 会在
  下一次心跳里再拿到同一条指令，没有这两个上限就会变成每 25 秒重下一次安装包）。
- **兼容旧版 agent**：不认识 `force` 的旧版本会忽略它、仍按自己的维护窗口执行；
  等它自动升级到支持 `force` 的版本后，按钮才是真正的"立即"。
- `AGENT_UPDATE_MODE=hold` 只停自动更新，不影响手动请求。

### `POST /api/agent/status`（M2，已实现）

```json
{ "agentId": "site-a", "agentVersion": "0.2.0", "arch": "amd64", "sshOk": true,
  "sites": [ { "slug": "demo", "state": "running", "since": "…", "lastError": null } ] }
```

`arch` 用于网页比较版本 / 选更新包；旧版 agent 不发，门户会保留上次从 `desired` 学到的值。
上报的版本 ≥ 未完成的手动更新目标版本时，门户自动清除那条更新请求。

### `POST /api/agent/register`（M2，已实现）

安装/启动时登记 agent 和公钥。成功后会**重写 A 上 `AUTHORIZED_KEYS_PATH` 的托管段**：

```
# BEGIN intranet-portal managed (do not edit)
restrict,port-forwarding,command="/bin/false" ssh-ed25519 AAAA… intranet-agent:3f9c21ab
# END intranet-portal managed
```

- 只改托管段，手工添加的密钥不会被冲掉；
- 命中重复 `agentId` 但指纹不同 → **409**（Windows 镜像克隆的典型症状）。

```json
{ "agentId": "3f9c21ab", "label": "W7-CHIS-01", "fingerprint": "sha256:…",
  "publicKey": "ssh-ed25519 AAAA… intranet-agent@3f9c21ab" }
```

### `GET /api/agent/v1/manifest?arch=amd64`（M3，已实现）

```json
{ "version": "0.3.1", "arch": "amd64", "size": 6641664,
  "sha256": "6594c4…", "path": "/api/agent/v1/binary?arch=amd64" }
```

二进制放在 `<DATA_DIR>/agent/intranet-agent-<版本>-windows-<arch>.exe`，
portal 按语义版本取每个架构最新的一个；拷入新文件立即生效，无需重启。

### `GET /api/agent/v1/binary?arch=amd64`（M3，已实现）

返回二进制，带 `X-Checksum-SHA256` / `X-Agent-Version` 头；支持 `Range` 续传（206）。

`/desired` 里的 `agent` 块：

```json
"agent": { "targetVersion": "0.3.1", "downloadPath": "/api/agent/v1/binary?arch=amd64",
           "sha256": "…", "size": 6641664, "minSupported": "0.2.0", "force": false }
```

`AGENT_UPDATE_MODE=hold` 时不下发自动更新块；网页手动更新仍会下发（带 `"force": true`）。

返回 agent 二进制，响应头 `X-Checksum-SHA256`；支持 `Range` 续传。接口版本代号固定为 `v1`，
即使将来协议演进也要长期可用 —— 老 agent 靠它完成自我更新。

### 站点管理（M1，网页使用）

| 方法 | 路径 | 说明 |
|---|---|---|
| `POST` | `/api/admin/sites` | 新增站点（校验 slug/端口/target，分配 `localPort`） |
| `PATCH` | `/api/admin/sites/{slug}` | 改名/改 target/启停 |
| `DELETE` | `/api/admin/sites/{slug}` | 删除（停用优先） |

写操作会 bump `revision`，agent 在下一次长轮询时收到。