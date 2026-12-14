# 系统设计（双项目）：intranet-portal + 站点客户端

> 状态：**开发完成（M0–M3），待上线**。门户与客户端（`intranet-agent`，Go 1.20）均已实现，
> 并在真实站点与本机假上游上验证过；剩余工作是部署与安全收口，见 `TODO.md` 的 P0/P1。
> **2026-11-29 修订**：认证已由 Cloudflare Access 改为门户内置密码登录（见 `ADR-0003.md`）；
> 下文提到 Access 的段落是当时的方案/备选，agent 的 CF Service Token 仍可选但非必需。
> **2026-12-08 修订**：备案接入完成，入口已从 Cloudflare Tunnel 改为 A 上 Caddy 443 直连
> （`/opt/edge`，LE 证书 + DNSPod DNS-01）；cloudflared 已停，容器/配置保留可回滚。
> **2026-12-08 修订**：三站点访问提速 —— 门户侧 gzip 兜底 + 静态资源缓存（见 §18）。
> 下文提到 Cloudflare/cloudflared 的段落是历史方案，实际以本节和 `OPS-LOG.md` 为准。
> 本文只定"边界、契约、阶段"，实现细节见各仓库 `docs/`。
> 相关文档：`SCENARIO-REVIEW.md`（为什么这么走）、`PORTAL-DESIGN.md`（单站可行性实测）、`OPS-LOG.md`（A 上已做的变更）。

---

## 0. 一句话

**门户（portal）是唯一的控制台和唯一的数据入口；站点客户端（agent）是一个哑巴调��器：读到期望状态就把隧道拉到一致，读不到就重试。**
没有"启动/关闭按钮"，没有"注册/注销调用"，没有本地状态机 —— 状态在门户，客户端负责收敛。

---

## 1. 两个项目

| | `intranet-portal` | 站点客户端（名字待定，暂记 `intranet-agent`） |
|---|---|---|
| 跑在哪 | A（云端，Docker） | B（内网 Win7 台式机，Windows 服务） |
| 技术栈 | **Go**（反代/注册/探活/API）+ **React(Vite)+TS**（导航页） | 待定（见 §8）：Go 1.20 静态 exe / C# .NET 4.8 / 现有 Python |
| 对外形态 | `intranet.example.com`（443 直连，Caddy 终止 TLS，门户自带登录） | 无入站；只向外发 SSH 和 HTTPS |
| 职责 | 站点清单（source of truth）、按 Host 反代、导航页、探活、审计 | 维持 `ssh -R` 进程、按期望状态增删、上报状态 |
| 不做什么 | 不跑隧道、不碰内网、不管理 SSH 密钥 | 不做 UI（长在门户上）、不做反代、不存站点清单 |

## 2. 拓扑

```
                       使用者（2 人）
                            │ https://intranet.example.com
                            ▼
        ┌──────────────── Caddy edge（A 上，443 TLS）────────────────────────┐
        │  intranet.example.com / *.example.com → 127.0.0.1:9000 (portal)     │
        │  example.com / www                    → 127.0.0.1:8081 (主页)       │
        │  （80 只做 301；证书 LE，DNSPod DNS-01 续期）                        │
        └────────────────────────────────┬────────────────────────────────────┘
                                         │ https（Caddy 终止 TLS）
                                         ▼
        ┌──────────────── A（Debian, 2GB）────────────────┐
        │  portal（Docker, host 网络, 127.0.0.1:9000）    │
        │    · Host 路由 → 127.0.0.1:<port>               │
        │    · 只代理清单里存在的 slug                     │
        │  sshd：127.0.0.1:<port> ← ssh -R（每站点一条）   │
        └───────────────────────┬─────────────────────────┘
                                ▲ SSH（B 主动出站，密钥认证）
                                │ HTTPS（拉期望状态 / 报状态，X-Agent-Token）
        ┌───────────────────────┴─────────────────────────┐
        │  B（Win7 台式机）：agent（Windows 服务）          │
        │    · 每站点一个 ssh -N -R 127.0.0.1:p:target     │
        │    · 30s 轮询 /api/agent/desired → 增删进程      │
        └───────────────────────┬─────────────────────────┘
                                │ 内网直连
                        ┌───────▼────────┐
                        │ 内网网站 C1..Cn │
                        └────────────────┘
```

## 3. 核心决策：从"推注册"改成"拉期望状态"

上一版设想是 agent 主动 `POST /api/sites` 注册。改成本文推荐的**声明式 + 调和**：

```
portal（清单） ──GET /api/agent/desired──▶ agent ──diff──▶ ssh -R 进程集合
      ▲                                      │
      └────────POST /api/agent/status────────┘   （每 30s + 变化时立即）
```

为什么这样更好：

1. **没有中间状态**：不存在"agent 认为注册了、portal 认为没注册"这种分裂；portal 就是清单，agent 只是收敛。
2. **漂移自愈**：B 重启、进程被杀、门户改了一条记录，30 秒内自动对齐，不需要人工"再点一次"。
3. **不需要事务性 API**：不做 POST/DELETE 的幂等、顺序、重试设计，只有 GET（期望）+ POST（状态）。
4. **多客户端天然支持**：以后两台 B 机，只要给它们不同的站点集合即可（`/api/agent/desired` 按 token 分租户）。
5. **加站点不需要重连**：每个站点**一条独立 ssh 进程**，新增/删除只影响自己那条，其他站点零中断。

对应地，"添加站点"这个动作发生在**门户的网页上**（表单：名称、slug、内网 `host:port`、入口路径），不再需要一个 Win7 图形客户端 —— 客户端只保留"首次配置"（门户地址 + 凭据 + SSH 目标）。

## 4. 数据模型

```jsonc
// data/sites.json（portal 持有，原子写）
{
  "schemaVersion": 1,
  "sites": [
    {
      "id": "01J...",            // ULID
      "slug": "demo",           // ^[a-z0-9-]{2,20}$，决定域名与端口
      "name": "某内网业务系统",
      "target": "192.168.1.10:8080",   // 内网地址（仅 agent 使用）
      "entryPath": "/demo/index.html", // 卡片点击落到哪
      "localPort": 20011,        // A 上 ssh -R 的监听端口，创建时分配后固定
      "agentId": "site-a",       // 归属哪台站点机
      "enabled": true,
      "createdAt": "...", "updatedAt": "..."
    }
  ]
}
```

`localPort` 分配：`20000 + 自增序号`（比 hash 好排查、不会撞），落库后不变。端口区间 `20000–29999` 硬性校验。

状态不进清单文件（避免频繁写盘）：

```jsonc
// 运行时内存 + /api/sites 输出时合并
{ "slug": "demo", "up": true, "checkedAt": "...", "latencyMs": 12 }
```

## 5. 契约（portal ↔ agent）

| 方法 | 路径 | 用途 |
|---|---|---|
| `GET` | `/api/agent/desired` | 返回该 agent 应有的站点集合 + `revision` |
| `POST` | `/api/agent/status` | agent 上报：版本、ssh 进程状态、每条隧道的 lastError |
| `GET` | `/api/sites` | 导航页用（前端 fetch） |
| `GET` | `/healthz` | 容器健康检查（二进制自带子命令，distroless 无 curl；需带 `Host: <portalHost>`） |

```jsonc
// GET /api/agent/desired
{ "revision": 12,
  "sites": [{ "slug": "demo", "localPort": 20011, "target": "192.168.1.10:8080" }] }

// POST /api/agent/status
{ "agentId": "site-a", "agentVersion": "0.1.0", "sshOk": true,
  "sites": [{ "slug": "demo", "state": "running", "since": "...", "lastError": null }] }
```

**认证**（2026-11-29 起，ADR-0003）：门户自带密码登录（`PORTAL_PASSWORD` → HMAC 会话 Cookie，作用域 `.<base-domain>`，**一次登录覆盖门户与所有站点子域**）。`/healthz`、`/api/agent/*`、`/api/admin/*` 豁免会话；agent 仍必须带 `X-Agent-Token`，管理接口仍要 `X-Admin-Token`。不做 OAuth/SSO。

## 6. 安全模型（必须写死在实现里）

1. **portal 不是开放代理**：只反代 `sites.json` 中 `slug` + `localPort` 命中的 Host；Host 未注册 → 404 门户页。
2. **目标地址校验**（在 portal 存记录时）：仅允许 RFC1918 / CGNAT 私有地址 + 端口白名单；拒绝 `127.0.0.1`、`169.254.*`、A 自身网段（防 SSRF）。
3. **agent 只做加法**：它只会连 `portal:443` 和 `A:22`，不监听任何端口。
4. **SSH 密钥**：B 上每次一个专用密钥（`tunnel` 账号 + `restrict,permitlisten="127.0.0.1:*"`），不与其他账号共用（`OPS-LOG.md` 里已踩过"同一把密钥能 root 登录"的坑）。
5. **认证**：门户 `PORTAL_PASSWORD` 会话覆盖门户与所有站点子域；`/api/agent/*` 用 `AGENT_TOKEN`（可选叠加 Service Token）；`/api/admin/*` 用 `X-Admin-Token`。

## 7. 阶段计划

| 阶段 | 目标 | 产物 | 判据 |
|---|---|---|---|
| **M0**（半天） | 门户最小闭环：Go 反代 + 一个手写 `sites.json` + 静态页 | 能用 `https://demo.example.com` 打开内网系统 | 302 的 `Location` 是 https 域名；卡片能点开 |
| **M1**（1–2 天） | 门户完整：React 导航页 + 探活 + `POST /api/sites`（网页加站点）+ 审计 | 网页上能加/删/停站点 | 加站点后 10s 内导航页出现且状态变绿 |
| **M2**（2–3 天） | agent 最小可用：Go/C# 服务 + 轮询 + 每站点一条 ssh + 状态上报 | B 重启后 1 分钟内自动恢复 | 拔插网线、重启 B、杀 ssh 进程，均自愈 |
| **M3** | 运维收尾：系统组关 40010、`GatewayPorts no`、备份脚本、镜像版本化 | 可交付 | `OPS-LOG.md` 待办清零 |

**M0 之前不要碰 agent** —— 门户单站跑通才知道反代/改写/认证有没有坑。

## 8. 未决问题（阻塞 M2）

1. **B 上能不能装 .NET Framework 4.8？**（医院台式机大概率没有管理员）
   - 不能 → agent 写 **Go 1.20**（最后支持 Win7 的 Go），静态单 exe、零运行时依赖，用 `x/sys/windows/svc` 做服务；
   - 能 → C# .NET 4.8 也行，但收益不大（既然没有 GUI 了，C# 的优势消失）。
   **我倾向 Go 1.20 静态 exe**：`scp` 一个文件过去、`sc create` 注册服务，卸载就是删文件。
2. **B 上还需要图形界面吗？** 站点管理搬到门户后，客户端只需要"首次配置 + 状态查看"。若不需要 → agent 纯 headless，工作量减半。
3. **agent 名字**（见 §9）。
4. **站点域名与 Access 应用是自动建还是手工建？** 平级命名下每个站点需要一条 DNS + 一个 Access 应用；用 CF API 建（需要 token）还是手工（1 个站点 1 分钟）。

## 9. 客户端命名候选

| 名字 | 优点 | 缺点 |
|---|---|---|
| **`intranet-agent`** | 与 `intranet-portal` 对称，一个词说清角色 | 平淡 |
| `tunnel-agent` | 直白（干的就是隧道） | 绑死 SSH；以后换传输就名不副实 |
| `outpost` | 前哨站 —— 内网里主动回连总部的那个点，气质最贴 | 需要解释一次 |
| `relay-agent` | 强调中继角色 | 与 portal 的反代职责容易混 |
| `site-agent` | 与"站点"对应 | 太泛 |

**推荐 `intranet-agent`**（仓库 `KotlinHero/intranet-agent`，exe/服务名 `intranet-agent`，配置 `agent.json`）。若你偏好有记忆点的名字，`outpost` 是这批里最好的。

---

## 10. 配置归属：不是"全搬到 web"，而是"按归属拆"

结论：**站点级配置全部搬到 web；机器级配置必须留在 B 上**（只有 B 自己知道 ssh 在哪、密钥在哪、往哪台 A 连）。

### 10.1 现有功能的去向

| 现项目功能 | 新归属 | 说明 |
|---|---|---|
| 跳板服务器 CRUD（可管理多台） | **消失** | 每个 agent 只有一个上行目标（A）。多跳板是原型里的过度设计 |
| 跳板"测试连接"（paramiko + 密码） | `intranet-agent check` | 一条命令诊断：到 portal 的 HTTPS、到 A 的 SSH 认证、端口绑定 |
| 代理 CRUD（名称/跳板/远程端口/转发地址） | **门户网页「站点」** | 表单字段：名称、slug、内网 `host:port`、入口路径、启用开关 |
| 手动填远程端口（40010） | **门户自动分配** | `20000+` 顺序分配后固定，杜绝撞端口 |
| 启动 / 关闭按钮 | **消失** | 换成门户上的「启用」开关（= `enabled` 字段），agent 30s 内调和 |
| 状态灯 | 门户卡片 | 真值来自 portal 侧 TCP 探活，不靠 agent 自报 |
| 仪表盘统计 | 门户首页 | 导航页本身就是仪表盘 |
| GUI 里的活动日志 | 门户「活动」页 + 本地日志文件 | agent 把 `lastError` / 事件上报，网页可见；本地留全量日志 |
| 设置 → SSH 执行文件路径 | 默认没有这个设置 | native 进程内 SSH；只有 `sshMode=external` 回退时才需要 `sshPath` |
| 设置 → 外观主题 | 消失 | web 只有一套主题 |
| bastions/proxies/settings.json | 门户 `data/sites.json` + 本地 `agent.json` | 前者是清单，后者是机器参数 |
| 密码 / DPAPI / askpass | **全部消失** | 只保留 SSH 密钥认证 |

### 10.2 agent 本地还剩什么

```jsonc
// C:\ProgramData\intranet-agent\agent.json
{
  "portal": "https://intranet.example.com",
  "agentToken": "...",                     // X-Agent-Token（门户下发/安装时填）
  "agentId": "site-a",
  "sshMode": "native",                     // 默认；external 才用 ssh.exe
  "sshKeyPath": "C:/ProgramData/intranet-agent/id_ed25519",
  "knownHostsPath": "C:/ProgramData/intranet-agent/known_hosts",
  "logLevel": "info"
}
```

上行目标（A 的地址/端口/用户）、站点清单、端口分配、A 的 host key —— **都从 portal 下发**（`GET /api/agent/desired` 里带上 `uplink`）。这样新机器上线只需：装 exe + 填 `portal` + `agentToken` + 放好密钥；native 模式不需要预装 Git。

**离线要能跑**：agent 把上一次的 desired 结果缓存到本地，portal 不可达时按缓存继续维持隧道（只停止变更），并在恢复后对齐。否则 portal 一维护，所有内网站点集体掉线。

### 10.3 既然没有 GUI，可观测性要靠这三处

1. **门户能看**：站点卡片（在线/离线/延迟）、活动流（agent 上报的 error/事件）；
2. **命令行能查**：`intranet-agent status`（进程/隧道/最后错误）、`intranet-agent logs -f`；
3. **Windows 事件日志**：服务启停、致命错误写入 Application 日志（值班时不用登机器翻文件）。

### 10.4 一次性运维动作（CLI 承接）

| 动作 | 命令 |
|---|---|
| 生成密钥并打印公钥（贴到 A 的 `authorized_keys`） | `intranet-agent keygen` |
| 配置向导（写 agent.json + 校验） | `intranet-agent init` |
| 诊断 | `intranet-agent check` |
| 注册/卸载 Windows 服务 | `intranet-agent install` / `uninstall` |
| 查看状态 / 看日志 | `intranet-agent status` / `logs -f` |

这几个命令替代了原来 GUI 里的"测试连接/保存/启动"按钮，而且可远程指导（把 `check` 的输出贴给我就能定位），比截图点按钮更可靠。

---

## 11. 客户端技术栈重估（去掉 GUI 之后）

### 11.1 需求变了：从"桌面应用"变成"服务程序"

| 需求 | 有 GUI 时 | 去掉 GUI 后 |
|---|---|---|
| 界面框架 | WPF/Qt —— **决定选型的主因** | **不存在** |
| 常驻形态 | 托盘程序（关窗口=断线） | Windows 服务 / 计划任务 |
| 子进程管理 | 简单 | native：没有子进程；external 回退才需要监督 N 个 `ssh` 进程、退避、静默启动 |
| 网络 | 无 | HTTPS + JSON 轮询 + 本地缓存（离线可跑） |
| 日志 | 界面上显示 | 文件 + Windows 事件日志 + 上报门户 |
| 交付 | 安装包/绿色版 | 单个产物 + `sc create` |

结论：**C#/WPF 的最大理由（界面生态）消失了，选型重新变成"哪种运行时最适合在 Win7 上无人值守地跑一个监控进程"**。

### 11.2 候选

| 方案 | 产物 | Win7 | 运行时依赖 | 服务支持 | 风险 | 判断 |
|---|---|---|---|---|---|---|
| **Go 1.20**（最后支持 Win7 的版本） | 单 exe ~7MB | ✓ | **无** | `x/sys/windows/svc` 原生 | 工具链 2024-02 起 EOL（无新 CVE 修复） | **推荐** |
| **C# / .NET Framework 4.8** | 单 exe ~4MB（Costura） | ✓ | **需装 4.8**（管理员+重启） | `ServiceBase` | 医院机器大概率装不了；但 .NET 4.8 仍在安全维护 | 若 B 上已装 4.8 则可接受 |
| Rust | 单 exe ~3MB | ✗（1.78+ 要求 Win10，只能钉 1.77 且更 EOL） | MSVC 运行库 | 需自己封装 | 收益不抵成本 | 出局 |
| Node/TS | 目录 + 运行时 | ✗（Node 18+ 要求 Win8.1+） | — | — | — | 出局 |
| Python 3.8 + PyInstaller | 单 exe ~15–30MB | ✓ | 无（自带） | 需 pywin32/nssm | 杀软误报高、启动慢、Py3.8 EOL | 维持现状可以，作为新项目不值 |
| **无自研二进制**：`nssm` 包一个 `.bat`（curl.exe + ssh.exe 循环） | 零构建 | ✓ | 依赖 Git Bash | nssm | PowerShell 2.0 无 `Invoke-RestMethod`，逻辑难维护、难诊断 | 只当兜底 |

### 11.3 Go 1.20 的两个具体顾虑与缓解

1. **EOL**：agent 不做服务端、不监听端口、不解析不可信输入，主要风险面是"作为 TLS 客户端连 Cloudflare"。缓解：
   - 依赖锁版本并 vendor（`go mod vendor`），不在服务器上 `go get`；
   - 只读访问 + X-Agent-Token，即使 TLS 被降级也拿不到有效凭据；
   - 在文档里写明"Win7 退场 = agent 升级到现代 Go 并顺带重写"的迁移路径（代码量小，代价可控）。
2. **SSH 实现**：默认用 `golang.org/x/crypto/ssh` 在进程内做 `tcpip-forward`，没有子进程，不需要 Git Bash；
   只有显式回退 `sshMode=external` 时才起 `ssh.exe`，那时才需要 `HideWindow` + `CREATE_NO_WINDOW`。

### 11.4 两个与语言无关、但决定部署方式的前提（需要你去确认）

1. **B 上有没有 .NET Framework 4.8？**
   `reg query "HKLM\SOFTWARE\Microsoft\NET Framework Setup\NDP\v4\Full" /v Release`
   ≥ 528040 = 4.8；≥ 394802 = 4.6.2；更低 = 老 4.x。
2. **B 上你有没有管理员权限？**
   - 有 → 可以装成 Windows 服务（任何语言都行，开机即跑，不用登录）；
   - 没有 → **装不了服务**（`sc create` 需要管理员），只能退到"登录时启动的计划任务"或启动文件夹快捷方式。这条与选语言无关，但会改变可靠性（机器重启后必须有人登录）。

### 11.5 推荐

**Go 1.20 单一静态 exe**，理由按重要性排序：

1. **零运行时依赖** —— 医院主机不给管理员是常态，`scp` 一个文件过去就能跑（若给管理员，`sc create` 注册成服务；不给，就放启动项）；
2. 交叉编译方便（Windows 上 `GOOS=windows GOARCH=386/amd64` 都行，Win7 32 位也能覆盖）；
3. HTTP/JSON/ed25519 用标准库，SSH 客户端用 `golang.org/x/crypto/ssh`（已在依赖里），依赖树很小；
4. 代码量小（~1000 行），两年后要迁到现代 Go 也是机械改动。

如果 §11.4 的第 1 条结果显示 **B 已经装了 4.8、且你有管理员**，那 C# 完全可以替代 Go（工作量接近，且 .NET Framework 仍在安全维护）—— 这时按你更熟的语言选即可。

---

## 12. 使用流程（按当前方案推演）

### 12.1 三段流程的真实形态

```
① 服务端上线（一次性）
   通配 DNS  *.example.com A → <A-IP>（DNSPod，TTL 600）
   Caddy edge :443: intranet.* / *.example.com → 127.0.0.1:9000；80 只做 301
   portal 容器（host 网络，绑 127.0.0.1:9000）
   认证:    intranet.* → 门户密码登录（会话 Domain=.<base-domain>）；/api/agent/* → AGENT_TOKEN
   sshd: GatewayPorts no（隧道口只绑回环）

② B 机接入（一次性）
   intranet-agent keygen
   intranet-agent init --portal https://intranet.example.com --agent-token <token>
   intranet-agent install
     ├ 生成 ed25519 密钥对（keygen 同时写 .pub）
     ├ 写 agent.json（portal / token / agentId / sshMode / key 路径）
     ├ 服务启动后 register → portal 写 A 上的 authorized_keys
     ├ sc create intranet-agent       → 注册为 Windows 服务
     └ check：HTTPS 通、SSH 认证通、能绑回环端口 → 打印结果
   默认 native：进程内 SSH，不需要 Git Bash；external 回退才要 ssh.exe
   此时建立的是【控制面连接】（HTTPS 心跳/长轮询），还没有数据面隧道

③ 加一个内网网站（日常）
   门户网页填表（名称 / slug / 内网 host:port / 入口路径）→ 保存
     t+0      portal 写 sites.json，revision+1
     t<1s     agent 长轮询立刻收到新 desired → 起一条 ssh -N -R 127.0.0.1:<port>:<target>
     t+1~3s   ssh 认证完成、A 上端口就绪
     t+1~3s   portal 探活转绿 / 用户直接访问（未就绪时 portal 先返回"连接中"页面，不是 502）
   ⇒ 外网 https://<slug>.example.com 可用
```

**删除/停用**是同一条链反向：门户删记录 → agent 停那条 ssh → 端口释放；可以只做"停用"（`enabled=false`），保留记录和端口。

### 12.2 "即刻可访问"的四个前提

| 前提 | 不满足时的后果 |
|---|---|
| **通配 DNS**（`*.example.com` → tunnel） | 每个新站点都要加 DNS 记录 → 手工已是分钟级，API 也要等生效 |
| **通配证书**（Universal SSL 的 `*.example.com`） | 新主机名要等边缘签发证书，几十秒~几分钟 |
| **通配 Access 应用 + 公开站 bypass** | 每个新站点都要建一个 Access 应用（API 可自动化，但多一次调用/失败点） |
| **长轮询**（agent 等变更，而不是 30s 定时） | 最坏情况等 30 秒才建隧道 |

四条都满足 → **1–3 秒**；缺一条就是分钟级。这四条建议在 M0 就定下来，后面不用返工。

### 12.3 两个自动化需要你点头的点

1. **portal 直接写 A 上的 `authorized_keys`**（它就跑在 A 上，bind-mount `/home/tunnel/.ssh`，由数据库里的公钥列表生成这个文件）。
   好处：agent `install` 真能"一键"，不用人工把公钥贴到 A；坏处：portal 多一个写系统文件的权限。
   替代方案：`install` 打印公钥，人工粘贴一次（安全但多一步）。
2. **Access 用通配应用 + 公开站 Bypass**（`*.example.com` Allow 两个邮箱；`stack.` / `www.` / apex 各自建 Bypass 应用），避免每个新站点都建一个 Access 应用。

### 12.4 失败时用户看到什么

| 情况 | 门户表现 |
|---|---|
| agent 离线（B 关机/断网） | 所有站点卡片灰色"agent 离线"，点进去是说明页 |
| 站点目标不可达 | 连接中 → 10s 后"内网目标无响应"，附 agent 上报的错误 |
| B 没有管理员权限装服务 | `install` 明确报错并给出"放入启动文件夹"的替代步骤 |

---

## 13. 决策清单（已定 / 待定 / 待验证）

### 13.1 已定（可以写代码了）

| # | 决策 |
|---|---|
| D1 | 拓扑：Caddy edge(443 TLS) → portal(host 网络,127.0.0.1:9000) → 127.0.0.1:<port> → ssh -R → B → C（Cloudflare 隧道已退役，保留回滚） |
| D2 | 门户 `intranet-portal`（Go + React/Vite/TS，Docker）；客户端 `intranet-agent`（Go 1.20 单 exe） |
| D3 | 域名：门户 `intranet.example.com`；站点**平级** `<slug>.example.com` |
| D4 | portal 是清单唯一真相；agent 拉期望状态（长轮询）+ 上报状态，无注册/注销事务 API |
| D5 | 每站点一条独立 `ssh -N -R 127.0.0.1:<port>:<target>`，增删互不影响 |
| D6 | 配置归属：站点级在 web；机器级（portal 地址/agentToken/agentId/sshMode/key 路径；external 才有 sshPath）在 `agent.json`；上行目标由 portal 下发 |
| D7 | 客户端无 GUI，只有 CLI：`keygen/init/check/install/uninstall/status/logs` |
| D8 | 认证：SSH 只用密钥；门户用 `PORTAL_PASSWORD` 会话；agent↔portal 用 `X-Agent-Token`（可选叠加 CF Service Token） |
| D9 | 密钥自动化：agent 生成密钥 → POST 公钥 → **portal 直接写 A 上 `/home/tunnel/.ssh/authorized_keys`** |
| D10 | 认证：门户内置密码登录（PORTAL_PASSWORD，会话覆盖 `*.<base-domain>`）；agent 用 `X-Agent-Token`，可选叠加 CF Service Token |
| D11 | 端口：portal 分配 `20000–29999`，落库固定；建站时检测冲突并顺延 |
| D12 | 探活：portal 侧 TCP connect `127.0.0.1:<port>`，作为卡片状态真值 |
| D13 | 隧道未就绪时 portal 返回"正在连接"页面并自动刷新，不返回 502 |
| D14 | agent 缓存 desired，portal 不可达时按缓存维持隧道 |

### 13.2 待定（按阶段，不阻塞 M0）

| # | 待定项 | 建议默认值 | 需在 |
|---|---|---|---|
| O1 | agentId 从哪来 | `install` 时传 `--agent-id`，缺省取主机名；portal 首次见到即建档 | M2 前 |
| O2 | A 的 host key 校验方式 | ✅ 已实现：portal 从 `data/uplink_host_keys` / `UPLINK_HOST_KEYS` 下发，agent 写 `known_hosts` 后严格校验；没配时 TOFU | M2 前 |
| O3 | agent 升级方式 | 手工 `scp` 覆盖 + `sc stop/start`（1–2 台不值得做自更新） | M2 后 |
| O4 | 服务运行账号 | LocalSystem + `C:\ProgramData\intranet-agent` 目录 ACL 收紧 | M2 前 |
| O5 | 审计粒度 | 只记站点变更（谁改的来自 CF Access 的 email 头）+ agent 事件；不记每个 HTTP 请求 | M1 前 |
| O6 | 反代可调项 | 站点记录预留 `rewrite`/`headers` 字段（默认空），先不实现 | M1 前 |
| O7 | `/` 根路径处理 | portal 按 `entryPath` 返回 302 | M1 前 |
| O8 | CF API Token 是否给 portal | 不给。DNS/Access 用通配一次配好；Service Token 手工建（1 台 1 分钟） | — |
| O9 | 仓库间契约放哪 | 契约以 `intranet-portal/docs/API.md` 为准，agent 侧引用 | M2 前 |

### 13.3 待验证（可能推翻设计，必须在对应阶段先验）

| # | 假设 | 验证方式 | 失败后果 |
|---|---|---|---|
| V1 | ~~Access 支持通配主机~~ 已作废：认证改走门户内置登录（ADR-0003），不再需要每站点 Access 应用 | — | — |
| V2 | **demo 登录不需要 IE/ActiveX 插件** | 拿真实账号在 Chrome/Edge 里走完登录 + 一个业务操作 | 需要 IE 内核 + 直连模式，导航方案对这类站点失效 |
| V3 | **Cloudflare 100 秒响应上限**不影响内网系统（导出/长同步） | 实测一次大文件导出/长请求 | 需要为这类操作用直连或分片 |
| V4 | ~~Win7 的 Git Bash ssh 参数~~ 默认 native 已不依赖它；external 回退仍需 `-o ServerAliveInterval` / `ExitOnForwardFailure` / `accept-new` | 在 B 上 `ssh -V` + `check`（仅 external） | 不用 external；或改用 native |
| V5 | B 机有管理员权限（能 `sc create`） | `whoami /groups` 看 Administrators | 只能用启动项，重启后需人工登录 |

---

## 14. agent 身份：由物理机派生唯一 ID

### 14.1 取什么、不取什么

| 来源 | 稳定性 | 无管理员可读 | 判断 |
|---|---|---|---|
| `HKLM\SOFTWARE\Microsoft\Cryptography\MachineGuid` | 重装系统才变 | ✅ 注册表对普通用户可读 | **主选** |
| SMBIOS UUID（WMI `Win32_ComputerSystemProduct.UUID`） | 换主板才变 | ✅ | **备用**（WMI 慢，部分机器返回全 0 / "To be filled by OEM"） |
| 网卡 MAC | 换网卡/插 USB 网卡/VPN 就变 | ✅ | ✗ 不可用 |
| C 盘序列号 | 格式化就变 | ✅ | ✗ 不可用 |
| 计算机名 | 可被改、可能重复 | ✅ | ✗ 只作展示用 |

### 14.2 生成规则

```
agentId = hex( sha256( MachineGuid 或 SMBIOS-UUID ) )[:8]        # 例如 "3f9c21ab"
```

- 8 位十六进制，够用（同一组织内不会撞），且**不泄露 MachineGuid 原文**；
- **幂等**：重装 agent、覆盖安装、换版本，agentId 都不变 → 站点归属不丢；
- 每次上报额外带 `label`（主机名 + 内网 IP，允许变）供门户展示，运营者可在门户里改成"门诊楼 3F 电脑"；
- `install --agent-id xxx` 可显式覆盖（克隆镜像场景必需，见下）。

### 14.3 一个必须处理的真实坑：医院常用克隆镜像

用同一份 Windows 镜像部署的多台机器可能共享 `MachineGuid`。此时第二台注册会撞 ID，后果是**两台机器抢同一批站点**。处理方式：

- portal 收到 `POST /api/agent/register` 时，若该 `agentId` 已存在且**指纹不同**（MachineGuid 哈希 + 主机名 + 首个网卡 MAC 的组合），返回 `409 id_conflict`；
- `install` 拿到 409 后打印明确指引：`请用 --agent-id <自定义名> 重新安装`（例如 `--agent-id clinic-3f`）；
- 门户上能看到"来源 IP / 主机名 / 首次上线时间"，方便人工确认是不是同一台。

## 15. agent 自动更新（已采纳"做自动更新"）

### 15.1 通道与产物

- 二进制由 **portal 自己托管**（它就在 A 上）：`GET /api/agent/v1/binary?arch=amd64` → exe + `X-Checksum-SHA256`；
- 清单：`data/agent/manifest.json`，由发布脚本生成（版本、架构、sha256、发布时间）；
- 下载失败可续传（`Range`）；校验不过直接丢弃，不落地为可执行文件。

### 15.2 触发与暂停

```jsonc
// GET /api/agent/desired 附带
"agent": { "targetVersion": "0.3.1", "downloadPath": "/api/agent/v1/binary?arch=amd64",
           "sha256": "...", "minSupported": "0.2.0" }
```

- `targetVersion` 由门户控制：填具体版本 = 灰度/钉版；`"latest"` = 跟随最新（1–2 台机器默认如此）；
- `minSupported` 低于它的 agent 仍能完成自我更新（所以更新接口必须长期稳定，放在 `/api/agent/v1/`）；
- 支持 `"targetVersion": "hold"` 一键暂停全部自动更新。

### 15.3 Windows 上替换运行中的 exe（关键细节）

Windows 允许**重命名**运行中的 exe，但不允许删除/覆盖。所以流程是：

```
1. 下载到  C:\ProgramData\intranet-agent\update\agent-0.3.1.exe，校验 sha256
2. 试运行 `--version` 确认能启动（防止发布坏包）
3. 把当前 agent.exe 重命名为 agent.prev.exe     ← 运行中允许 rename
4. 把新文件 copy 为 agent.exe
5. 退出进程（exit code 2）
6. Windows 服务恢复策略（安装时已写）: sc failure intranet-agent reset=86400
                                   actions= restart/5000/restart/15000/restart/60000
   → SCM 5 秒后用新的 agent.exe 拉起
7. 新进程启动时若版本已是 0.3.1，则删除 agent.prev.exe；否则保留以便回滚
```

回滚：门户把 `targetVersion` 指回旧版本，或运维执行 `intranet-agent rollback`（把 `agent.prev.exe` 换回来再重启）。

### 15.4 更新策略

| 策略 | 说明 |
|---|---|
| 只在维护窗口更新（默认 `02:00–05:00` 本地时间） | 避免白天切换时 1–2 秒的隧道中断 |
| 更新前先把隧道进程"优雅停" | 让 ssh 自己退出，别留孤儿进程 |
| 失败计数 | 连续 2 次更新失败 → 门户标记 `update_failed` 并停止自动重试，等人看 |
| 完整性 | 先 sha256；后续可加 ed25519 签名（Go 标准库自带，成本很低） |
| 门户自身更新 | 不自动（`docker compose pull && up -d` 手工），避免同时动两端 |

### 15.5 为什么不让 agent 走 GitHub/对象存储下载

A 到大陆的公网质量差（你们 `update.sh` 里在 ghcr 上踩过 10KB/s），而 **portal 就在 A 上**，走 Cloudflare Tunnel 下载是同一台机器出网；如果实测慢，还可以让 agent 用已有的 SSH 通道下载（给 `tunnel` 配一个 `command=` 只允许取指定文件的账号）。先按 HTTPS 实现，留这个后路。

### 15.6 手动更新：网页上一键「立即更新」（2026-12-12）

自动更新是"跟随最新 + 维护窗口"，适合无感升级；但排障时经常需要**现在**就把某台
agent 换到最新版本。`/agent` 页面因此多了架构 / 当前版本 / 最新版本三列，落后的行有
「立即更新」按钮（`POST /agent/update`，需登录会话 + 同源校验，写审计）。

```
网页点按钮 → portal 写 <DATA_DIR>/agent_updates.json（一台 agent 一条）
           → agent 下一次 desired（≤25s）拿到 agent{force:true}
           → agent 跳过 updateWindow → 下载 → 校验 sha256 → 替换自身 → exit 2
           → SCM 拉起新版本 → status 上报新版本 → portal 删除请求
```

刻意的约束：

- **只按 agent 上报的 `arch` 选包**。猜错架构（给 386 机器发 amd64）会让 exe 起不来，
  而回滚逻辑在新 exe 里 —— 永远跑不到，只能人工去现场改名。多台架构未知时宁可不发。
- 旧版 agent 不带 `agentId`：全站只剩一台没上报架构时，门户按它的 `arch` 认领请求；
  多台未知就等（新版 agent 会在 desired 里带 `agentId`、在 status 里带 `arch`）。
- `force` 只跳过维护窗口，**不跳过 sha256 校验**；失败不会留下半截可执行文件。
- 请求落盘、2 小时超时、可取消；`AGENT_UPDATE_MODE=hold` 只停自动更新，不影响手动。

## 16. agent 的首次安装：从门户下一个 exe，双击即可

自动更新（§15）解决"已经在跑的 agent 怎么升级"，**首次安装**是另一条路径，且发生在
现场（Win7 台式机、可能是 32 位、可能没有 Git、只有浏览器和远程指导）。

### 16.1 决定：下载物就是一个 exe，且就是 agent 本体

不额外做安装器，也不打包 zip/bat。理由：

| 方案 | 问题 |
|---|---|
| zip（exe + install.bat + README） | 解压、bat 编码（cmd 的代码页）、Chrome 对 exe 的拦截都得逐个解释；多文件就会丢文件 |
| 单独的 installer.exe（内嵌 agent） | 多一个产物要跟版本同步；内嵌等于存两份 8MB |
| **agent 本体（选中）** | agent 是**控制台子系统**程序，双击天然弹终端；`setup` 子命令承载全部安装逻辑 |

所以 `agentdist` 里的那个 exe 既是自动更新的包，也是首次安装的包 —— 页面上显示的
sha256 就是你要装的字节，不存在版本漂移。

### 16.2 安装流程（幂等，可反复执行）

```
keygen（有则保留）→ 复制自身到 %ProgramData%\intranet-agent → 写 agent.json
→ 诊断（拉 desired + SSH 握手 + 申请端口，失败不阻塞）→ 安装/重启服务
```

几个硬性细节：

1. **必须先把自己复制到数据目录再注册服务**。服务注册的是 `os.Executable()`，自动更新
   用 `filepath.Dir(exe)` 当 DataDir；从 `Downloads` 直接 install 会导致"用户清下载目录服务就废"。
2. **覆盖旧 exe 前先停服务**：Windows 上运行中的 exe 不能被 rename 覆盖。
3. **控制台切 UTF-8**（`SetConsoleOutputCP(65001)`）：Win7 中文版是 cp936，Go 输出是 UTF-8。
4. **非管理员时自提权**：`ShellExecute(verb="runas")` 拉一个提权的自己，参数原样带过去。
5. **失败不装死服务**：诊断失败只打印原因，服务照装 —— 它自己会重连。

### 16.3 分发入口放在登录之后

`GET /agent`（页面）、`GET /agent/download?arch=`（exe）、`GET /api/agents`（在线状态）
都在会话保护里，**没有给 `/agent*` 开登录豁免**（安全模型 §6 / AGENTS.md 硬规则 #11 不变）。

- 页面用服务端模板渲染：收藏 `/agent` 后点开 → 登录 → 直接下载，不需要先进首页。
- 页面顺带展示 `AGENT_TOKEN`（折叠）与已登记 agent 的在线状态，装完能立刻确认。
- 32 位排前面并注明"64 位系统也能跑"，因为拿错架构的表现是"不是有效的 Win32 应用程序"。

### 16.4 站点归属：不需要手填 agentId

当前 `desired` 把**所有启用站点**下发给每台 agent，`site.agentId` 只是登记字段（表单已移除）。
单站点机部署下这等价于"自动认领"。多站点机需要真正的归属过滤时再改契约：
`desired` 带上 `agentId`，服务端按 `site.agentId` 过滤，空值交给唯一在线的那台。

## 17. 持续交付：合并 PR 即上线（推模式）

### 17.1 为什么是 CI 推，而不是 A 拉

A 在国内，`git clone` / `ghcr pull` 到 GitHub 的通路就是 OPS-LOG 里记的那个坑。
GitHub Actions 的 runner 在 GitHub 内网，**把源码打 tar 推给 A** 是最短、最稳的一条路：

```
PR ──▶ Actions: gofmt/vet/test + 前端产物一致性
合并 main ──▶ Actions ──tar──▶ ssh deploy@A ──▶ /usr/local/bin/portal-deploy
                                               └─ 换源码 → 构建镜像 → 重启 → 60s 健康检查
                                                  └─ 失败 → 用 rollback tag 恢复旧镜像
```

A 侧只需要 22 端口可达（已经可达，密码登录已关、fail2ban 在跑），且**不需要**出网到 GitHub。

### 17.2 安全边界：`authorized_keys` 里只有强制命令

```
command="sudo -n /usr/local/bin/portal-deploy",no-pty,no-port-forwarding,... ssh-ed25519 AAAA... portal-ci
```

- 泄露 secret 的攻击者最多能"部署一次 main 最新代码"，拿不到 shell、不能转发端口。
- sudoers 只放行两个固定绝对路径，所以 **root 侧脚本不能随仓库变化** ——
  `deploy/ci-deploy.sh` 是安装源，装到 `/usr/local/bin` 后由人工重跑 `ci-setup-a.sh` 才更新。
- 必须承认的信任边界：合并进 main 的 `deploy/install.sh` 会以 root 在 A 上跑（要它构建/重启）。
  **分支保护 + CI 必过 + PR 评审**是这条链上唯一的防线，不可省。
- `DEPLOY_KNOWN_HOSTS` 固定 A 的 host key，不用 `StrictHostKeyChecking=no`。

### 17.3 agent 的版本号：被比较逻辑反过来约束

`internal/agentdist.CompareVersions` 只比前 3 段数字，后缀走字典序。因此 CI 用

| 触发 | 版本 |
|---|---|
| 合并到 main | `0.4.<GITHUB_RUN_NUMBER>`（仓库级单调递增，永不回退） |
| 打 tag `vX.Y.Z` | `X.Y.Z` |

不能用的写法：`-dev.9`/`-rc1` 之类后缀（`dev.9 > dev.12`）、`+<build>`（会被丢弃）、
四段式（第 4 段不参与比较）。**每次合并都会发版**，所以 Win7 那台会在夜间更新窗口自动升级；
要停就设 `AGENT_UPDATE_MODE=hold`（已有）。

### 17.4 回滚

`portal-deploy` 在构建前把当前镜像打成 `intranet-portal:rollback`；`install.sh` 失败
（构建失败或 60s 内健康检查不过）就把它切回去并 `up -d --no-build`，workflow 同时变红。
源码上一版留在 `/opt/intranet-portal-src.prev`，方便人工对照。

agent 侧没有"回滚"概念：上传的 exe 只有在门户 `/agent` 页面被点击、或 agent 自动更新时才生效，
把坏文件从 `data/agent/` 删掉即可退回上一版本（agentdist 永远挑最高版本）。

## 18. 站点访问提速：gzip 兜底 + 静态缓存（2026-12-08）

**症状**：三个站点加完，"点开很慢"，一个登录页要十几秒。

**实测（在 A 上直接量隧道口，绕开门户层）**：

| 指标 | 值 |
|---|---|
| 新建一条隧道连接（sshd → B → 内网 target） | 0.33–1.79 s |
| 复用热连接 | 30–60 ms |
| 隧道吞吐 | 35–76 KB/s；并行 3 条合计只有 30 KB/s（带宽/丢包受限，不是 RTT） |
| A ↔ B 的 TCP | minrtt 27–48 ms、rtt 120–150 ms、重传 0.5–13%、乱序上千包 |
| `ext-all.js` | 717 499 B，`Content-Type: application/octet-stream` → Tomcat 不压，原样过隧道约 20 s |

结论：**B 的出口线路改不了，能改的只有"要过隧道的字节数"**。Caddy 的 `encode` 只压缩
`Caddy → 浏览器` 这一段，对最贵的 `B → A` 那一段没有任何帮助。

两处改动（`internal/proxy/compress.go`、`internal/proxy/cache.go`）：

1. **门户侧 gzip 兜底**：上游已经压过的（css、`.jsc`）原样透传不动；按扩展名判定可压的响应
   （`.js`/`.jsc`/`.css`/`.json`/`.svg`/`.map` …）如果上游没压，由门户压后发给浏览器：
   客户端支持 `br` 时用 brotli（JS/CSS 通常比 gzip 再小 15–20%），否则退回 gzip；
   `COMPRESS_BROTLI=0` 可一键关掉。
   `upstreamTransport.DisableCompression` 仍为 `true`——门户不替上游解压。
2. **静态资源缓存**：GET 200、静态后缀/图片/字体、无 `Set-Cookie`、≤8 MB 的响应进门户内存缓存
   （默认 30 分钟，`STATIC_CACHE_TTL` 可调，`0` 关闭），同时把上游的 `no-store` 改写成
   `private, max-age=<TTL>` 并给 `ETag`：第二个用户/第二次访问不再过隧道；浏览器在 TTL 内
   直接用本地副本，来复验时门户直接回 304。**内容哈希 URL**（`manage.<hash>.js`、`?v=<hash>`）
   用更长的 `STATIC_CACHE_IMMUTABLE_TTL`（默认 168h）：这类资源内容一变 URL 就变，不必每小时回源。

**边界**：

- HTML 不缓存（内网老系统的入口页是动态生成的，缓存会把登录态/按钮状态冻住）；
- `Range` 请求既不进缓存、也不命中缓存（否则会破坏断点续传/大文件导出）；
- 缓存随清单变更清空（`Handler.Invalidate`）；
- 上游换版本最多滞后一个 TTL（默认 30 分钟）。真要立刻生效就重启容器或调小 TTL。

**站点级 CSP**（`internal/proxy/csp.go`）：老系统把内网服务器写成绝对 URL，访问者不在那个网段
时会挂到 TCP 超时（实测 20 秒级），同步脚本还会阻塞解析。站点可以配一条 CSP，由门户追加到
**HTML** 响应上，让浏览器在发请求前就拦掉。默认关闭、按站点开关（见 `docs/API.md`）。

**没做的**：B 侧（Windows）的 TCP 拥塞控制、SSH 的 `-C` 压缩都依赖 agent，A 上改不了。
要再快只能换 B 的出口线路，或让 agent 侧开通道压缩。

### 2026-12-12 补：第三层——把压缩挪到隧道之前（agent 侧）

上面的 gzip 在隧道之后，只能省 `A→浏览器`；实测 `ext-all.js` 冷访仍要 ~20 s。
真正的修法是在 B 上压：`intranet-agent` 的 `internal/compressproxy` 给每条 `ssh -R`
在 B 上起一个只监听回环的 HTTP 反代，把转发目标指向它，响应当场 gzip 再进隧道。
浏览器 / 门户 / Caddy 都只看到标准 `Content-Encoding: gzip`，**协议与门户代码零改动**
（`cache.go` 本来就支持缓存 upstream 的 gzip 响应，`compressWriter` 见到
`Content-Encoding` 会跳过，`TestSiteCacheFallsBackForNonGzipClient` 钉着）。

- 实测压缩比 2–5x：`font-awesome.css` 39 745 → 7 508 B，`ext-all.js` 717 499 → 约 190–200 KB；
- 只压文本类 200；`Range`、`HEAD`、`SSE`、`101`、`no-transform`、已压缩、<1 KB 一律透传；
- `Host` 原样透传（Tomcat 用它生成 302），代理启动失败自动回退直连；
- 关闭开关：B 的 `agent.json` 里 `"compress": "off"`（认 `false`），重启服务生效。

**注意**：SSH 自身的 `-C` 压缩在 native 模式下走不通 —— `x/crypto/ssh` 的
`supportedCompressions` 只有 `none`，即使 A 的 sshd 配了 `Compression yes` 也不会协商。
所以压缩只能做在隧道之前，不能指望 `ssh -C`。

### 2026-12-14 实测：三层里真正起作用的是哪一层

在门户上用真实账号量了三个站点（公网 → Caddy → 门户 → 隧道）：

| 场景 | 结果 | 说明 |
|---|---|---|
| 体检 `cytj` 登录页 | 1.8 s / 512 KB | 本来就快；最大项是 3 张登录背景 JPEG，压缩层帮不上 |
| 健管 `jkgl` 登录页（冷） | 9.4 s / 3.2 MB | 3.0 MB 单张 PNG 占 8.3 s，**图片不过压缩层** |
| 健管 登录页（热） | 0.4 s / 6 KB | 30 m 静态缓存 + `max-age` 改写生效 |
| HIS `phis` 登录页（CSP 关） | DCL 22.0 s / load 23.2 s | 元凶是同步 `<script>` 指向 `http://<内网>:9000/PASSTools/js/McLoader.js`，单条 20.8 s |
| HIS `phis` 登录页（CSP 开） | DCL 2.8 s / load 5.4 s | 浏览器在发出前就拦掉，解析不再被阻塞 |

两条与上面描述有关的修正：

1. **门户侧 brotli 现在基本空转**。agent 侧 `compressproxy` 上线后，站点文本响应到达门户时
   已经带 `Content-Encoding: gzip`，`compressWriter` 按设计跳过、不再二次压缩。实测
   `/cytj/sencha…jsc` 751 891 B → 210 924 B 是 **B 侧压的**；门户自己那份 br 只覆盖
   「上游没压」的少数响应和门户静态资源。`COMPRESS_BROTLI` 留着无害，但别再按
   「再省 15–20%」做预算。
2. **CSP 是唯一能消掉 20 秒级挂起的机制**（压缩和缓存只影响字节数）。它的代价是
   「内网绝对地址上的功能在浏览器里直接消失」：HIS 的 `PASSTools` 控件脚本、健管的 IM/头像。
   放行清单必须显式列出本机控件端口（C-Lodop `8000`/`18000`，实测还有 `3000`），
   否则打印会静默失效。策略样例见 `docs/API.md` 的「站点级 CSP」。

剩余最大项是**图片字节**（健管 3.0 MB PNG、HIS 336 KB `bg@2x.png`），任何压缩层都不碰图片；
要做只能加「门户侧图片重编码」（PNG→WebP/AVIF），属新功能。
