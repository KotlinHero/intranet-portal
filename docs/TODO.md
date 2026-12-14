# 未完成事项（TODO / 状态台账）

> 维护规则：**只记"还没做完"的事**，做完就打勾并在同一行留下验证方式；超过两周的条目要么重排优先级，要么删掉并说明为什么不做。
> 设计理由在 `ARCHITECTURE.md` / `ADR-*.md`，运维已改动的历史在 `OPS-LOG.md`，不要在本文里重复。

## 进度总览

| 阶段 | 内容 | 状态 |
|---|---|---|
| M0 | 反代 + 探活 + 内嵌导航页 | ✅ |
| M1 | React 导航页 + 网页增删站点 + 端口分配 + 审计 | ✅ |
| M2 | agent 接口（长轮询/状态/公钥登记）+ 客户端调和循环 | ✅ |
| M3 | 自动更新 + 备份/发布脚本 | ✅ 代码完成 |
| M3b | 门户内下发 agent（`/agent` 页面 + 单 exe 双击安装 + 在线状态） | ✅ 代码完成（2026-11-30），Win7 真机待验 |
| **上线** | 门户部署、ingress 切换、B 机安装、安全收口 | 🟡 门户+密码登录、B 机/agent、安全组收口已完成（公网仅 22/80/443）；余 B 机重启/断网演练 |
| **直连** | 备案接入 → 甩掉 Cloudflare 的跨洋链路 | ✅ 2026-12-08：443 直连 + 真证书 + DNSPod 解析上线；cloudflared 已停（配置保留）；见 P6 |

---

## P0 上线门户（阻塞一切）

| # | 事项 | 谁 | 验证 |
|---|---|---|---|
| 1 | A 上建 `/opt/intranet-portal/{docker-compose.yml,.env,data/}`，`.env` 填 `ADMIN_TOKEN`/`AGENT_TOKEN`/`UPLINK_HOST`/`AUTHORIZED_KEYS_DIR`（可用 `deploy/install.sh`） | 我 | ✅ 2026-11-29 用 install.sh 完成；`docker compose config` 通过 |
| 2 | 构建并起容器（首次在 A 上 `build`，之后走镜像） | 我 | ✅ 2026-11-29 镜像 16.8MB；`compose ps` healthy；`-healthcheck` 0；公网 `/healthz` 200 |
| 3 | cloudflared ingress：门户域名 + `*.example.com` → `127.0.0.1:9000`（替换现在 `demo → 40010` 那条） | 我 | ✅ 2026-11-29 已加 `intranet` + `*.` 规则；DNS 通配改 Tunnel；`intranet` 可访问 |
| 4 | 重启 cloudflared（全站 2–5s 中断） | 我 | ✅ 2026-11-29 已重启；`opengym.*` 与裸域仍 200，cloudflared `Up` |
| 5 | 启用门户密码登录（`PORTAL_PASSWORD`，替代 Cloudflare Access）；agent 仍用 `X-Agent-Token` | 我 | ✅ 2026-11-29 已部署；未登录 302、错密码 401、登录后门户/API 200；HTTPS 会话实测通过 |
| 6 | 把通配 `*` A 记录改成指向 tunnel 的 CNAME（`<tunnel-id>.cfargotunnel.com`，橙色云） | 你/给 token | ✅ 2026-11-29 已在控制台改成 Tunnel 记录；随机子域不再 521 |
| 7 | 备份上定时任务（`deploy/backup.sh` + crontab） | 我 | ✅ 2026-11-29 `/etc/cron.d/intranet-portal-backup`（03:30）；手动跑出 `data-*.tar.gz` |

## P1 安全收口（A 服务器）

| # | 事项 | 谁 | 验证 |
|---|---|---|---|
| 8 | **云厂商安全组关掉 40010** | **你** | ✅ 2026-12-08 已删 40010-40012（与 8443）；公网只剩 22/80/443 |
| 9 | **`GatewayPorts no`**（现在 `yes` 会覆盖客户端的 `127.0.0.1` 绑定，实测过） | 你 | ✅ 2026-11-29 已改并 reload；`sshd -T` 为 `gatewayports no`；2026-12-08 复核仍为 no |
| 10 | `PasswordAuthentication no` + 装 `fail2ban`（22 端口在被爆破，见 OPS-LOG） | 你 | ✅ 2026-11-29 已关密码登录；fail2ban sshd jail 运行中（启动即封 2 个爆破 IP） |
| 11 | 确认 `tunnel` 账号的 `authorized_keys` 由 portal 托管（托管段存在、权限 600） | 我 | 🟡 2026-11-29 用临时 agent 实测写入成功并已清理；等 B 机 register 后复核 |
| 12 | （可选）sshd 换高位端口 + 安全组只放行你的出口 IP | 你 | 旧端口不可连 |

## P2 客户端上线（B 机，Win7）

| # | 事项 | 谁 | 验证 |
|---|---|---|---|
| 13 | **确认 B 机有管理员权限**（没有则 `install` 只能退化成启动项，重启后需人工登录） | **你** | `whoami /groups` 含 Administrators |
| 14 | 装 agent：`keygen` → `init` → `install`（native 进程内 SSH，不再需要 Git Bash） | 你/我远程指导 | `intranet-agent check` 全绿；`sc query intranet-agent` RUNNING |
| 15 | 停掉旧的 PyInstaller 工具（否则两个进程抢同一端口） | 你 | B 上无 `SSH-Tunnel-Manager.exe` |
| 16 | 在门户网页把现有医院系统登记为站点（`slug=demo`、target `192.168.1.10:8080`、entryPath `/demo/index.html`） | 我 | 卡片变绿；`https://demo.example.com/demo/index.html` 可打开 |
| 17 | 观察 24h：断线重连、agent 心跳、日志轮转 | 我 | 门户卡片无长时间离线；`logs` 无异常堆积 |

## P3 待验证假设（可能改设计，不阻塞上线）

| # | 假设 | 怎么验 | 不成立怎么办 |
|---|---|---|---|
| V1 | ~~Cloudflare Access 通配主机~~ 已作废：改用门户内置登录（ADR-0003），站点子域与门户共用会话 | — | — |
| V2 | 医院系统不需要 IE/ActiveX 插件 | 真实账号在 Chrome/Edge 走完登录 + 一个业务操作 | 该站点只能走"直连模式"（SOCKS），导航方案对它失效 |
| V3 | Cloudflare 100s 响应上限不影响导出/长同步 | 实测一次大文件导出 | 为这类操作提供直连入口 |
| V4 | ~~Win7 的 Git Bash ssh 支持 `accept-new` / `ExitOnForwardFailure` / 多 `-R`~~ | 默认 native 已不依赖 Git Bash；external 回退才需要（本机 Git Bash 已验证） | 不用 external；或改用 native |
| V5 | B 机可长期常驻（不休眠、不重启） | 观察一周 | 电源计划设为"从不睡眠"；必要时换小主机 |

## P4 代码遗留 / 技术债

| # | 事项 | 优先级 | 说明 |
|---|---|---|---|
| 18 | ~~导航页显示 agent 上下线~~ | — | ✅ 2026-11-30 `GET /api/agents` + 首页顶栏 chip + `/agent` 页表格；`internal/webui/agentdl_test.go` 覆盖在线/离线/从未心跳 |
| 19 | 「活动」页（`/api/admin/audit` 已有接口，前端没做） | 中 | 1–2 人场景可先用 curl 看 |
| 20 | `minSupported` 只下发不强制 | 低 | 需要 agent 侧判断并进入 `Failed` |
| 21 | 站点级 `headers` 已生效，但 `reserved`（逐站点改写规则）仍未使用；`Location` 的域名替换分支未覆盖非常规跳转 | 低 | 等真实站点出问题再补 |
| 22 | `audit.log` 无轮转 | 低 | 变更极少，年增长可忽略 |
| 23 | agent 未写 Windows 事件日志（只有文件） | 低 | 服务启停/致命错误进 Application 日志 |
| 24 | agent 无单实例保护（两个进程会抢端口） | 低 | 加命名 Mutex；`setup` 重跑会先停服务，但用户手动双击 + 服务同时在跑仍有窗口 |
| 25 | 镜像版本化 + GHCR（`ghcr.nju.edu.cn` 镜像源） | 中 | 现在是"CI 推源码、A 上本地 build"；回滚靠 `intranet-portal:rollback` tag。走 GHCR 还要解决 A 拉取速度 |
| 26 | ~~GitHub Actions~~ | — | ✅ 2026-11-30：PR 跑 vet/test + 前端产物一致性；合 main 自动部署（`.github/workflows/ci.yml` + `deploy/ci-deploy.sh`）。agent 仓库同时构建双架构并推到 `data/agent/`。A 侧一次性 `deploy/ci-setup-a.sh` |
| 27 | `deploy/install.sh`：把 P0 的第 1/2/7 步脚本化 | 中 | 脚本已就绪（同步 HEAD/.env/构建/健康检查/备份 cron），待 A 上实跑 |
| 28 | 门户自身升级流程（`compose pull && up -d` + 回滚 tag） | 低 | 与 agent 更新解耦，手工触发 |
| 33 | 首次安装的 `AGENT_TOKEN` 仍要人工粘贴一次 | 中 | 需要"一次性安装票据"（门户签发短时票据 → agent 兑换 token），否则 token 只能从 `.env` 抄 |
| 34 | `site.agentId` 字段没有实际语义 | 中 | `desired` 不过滤、表单已移除；多站点机上线前必须实现归属过滤（见 ARCHITECTURE §16.4） |
| 35 | `/agent` 页不显示"这台机器装过什么" | 低 | 现在显示的是服务端视角的登记表；浏览器侧无从判断，除非装个本地探测脚本 |
| 36 | exe 未签名，Win7 上 Chrome/Defender 会给"未知发布者/不常下载"提示 | 低 | 自签名证书 + `signtool`；Win7 对 SHA-256 代码签名需要补丁 |
| 37 | CI 部署密钥轮转 | 低 | `deploy` 用户的两把 key 没有过期机制；建议每季度换一次（重跑 `ci-setup-a.sh` 即可，旧 key 会被托管段替换） |
| 38 | 自动部署没有"部署前人工确认" | 低 | 现在合并即上线；要审批就在 workflow 里给 deploy job 加 `environment:`（GitHub 环境可配 required reviewers） |
| 49 | 站点静态缓存没有主动失效接口 | **高** | 现在有两层 TTL：普通静态 30m、内容哈希 URL **168h**（2026-12-14 实测 `private, max-age=604800`）。上游白天升级会被挡住，只能等 TTL 或重启容器。建议 admin 接口加一个 cache epoch / 「清缓存」按钮。 |
| 50 | 首访仍受 B 机出口带宽限制 | 中 | ✅ 2026-12-14 确认已生效：站点文本响应进隧道前已被 agent gzip（实测 `/cytj/sencha…jsc` 751 891 B → 210 924 B，`content-encoding: gzip` 来自 B 侧而非门户）。剩线路本身（重传 9–15%、rtt 195ms）与图片字节，要再快只能换出口、QUIC/KCP，或做图片重编码 |
| 51 | 隧道热连接没有预热 | 低 | 空闲 120s 后首访每条新连接要 0.3–1.8s；可每 45s 对每个启用站点发 1–2 个 HEAD 保活（会多几条上行请求，需评估对老系统的噪音） |
| 52 | 手动更新没有进度/失败回报 | 低 | 现在只有「已请求 / 完成（版本追平）」两态，下载失败要等 2h 超时；agent 在 status 里回报 updateError/progress 后可精确显示 |
| 53 | 站点级 CSP 只上了 HIS / 健管，且需要现场复核 | 中 | 2026-12-14 已配（`phis`、`jkgl`）：HIS 首屏 DCL 22.0 s → 2.8 s、load 23.2 s → 5.4 s；健管那 3 条内网绝对地址（`192.168.2.77` logo、`192.168.2.79:4420` IM 头像/negotiate）改为浏览器直接拦截。**待现场确认**：HIS 打印/读卡/电子签名（`PASSTools/js/McLoader.js` 已被拦，登录与菜单不受影响）、健管 IM 与头像在院内也会消失。体检/省基层暂不需要（体检本来就 1.8 s），要配按需照 HIS 的放行清单抄。 |

## P5 文档

| # | 事项 | 状态 |
|---|---|---|
| 29 | README 的部署章节按 A 上真实路径（`/opt/intranet-portal`）重写 | ✅ 已按 `deploy/install.sh` + `/opt/intranet-portal` 重写（2026-11-29） |
| 29b | 两个新仓库**已脱敏**（占位符 + `deploy/inventory.yml` 忽略），可随时转 public | ✅ 已备好；当前仍 private |
| 30 | `CHANGELOG.md` 起步（M0–M3 回溯） | ⬜ |
| 31 | 归档 `simple-ssh-tunnel-manager`（保留作原型参考） | ✅ 已转为 private 并 archive（2026-11-28），README 顶部标注指向本仓库 |
| 32 | agent 原生 SSH（x/crypto/ssh）迁移：默认 native、external 回退 | 🟡 代码 + 进程内 sshd 集成测试完成（2026-11-29）；Win7/A 真机待验 |

---

## P6 备案接入完成后：切直连、撤 Cloudflare（✅ 2026-12-08 完成）

**为什么做**：Cloudflare 把隧道路由到洛杉矶（`location=lax01–lax13`），实测 71 字节的
`/healthz` 也要 **1.4–3.8s**；换 `protocol: http2` 无效（p50 1.60s vs 1.57s，已回滚）。
直连入口本身是快的：**TTFB 0.10–0.13s**（门户首页 0.006s）。

**结果**（2026-12-08）：备案接入通过，`:8443` 带 SNI 不再被重置；入口改为
`/opt/edge`（Caddy 80/443，按 Host 分发），证书走 DNSPod DNS-01 自动续期；
注册局 NS 改回 DNSPod；`cloudflared` 已停（容器与配置保留，可回滚）。
下面保留当时的卡点与执行记录，便于复盘。

| # | 事项 | 验证 |
|---|---|---|
| 48 | **备案审核期间临时回退**：`xuzheng` 密码（仅限 B 机出口 IP）+ `GatewayPorts yes` + 旧客户端绑定 `0.0.0.0:40010`（旧客户端与 B 机未做任何改动） | ✅ 2026-11-30 生效；2026-12-08 已按 `OPS-LOG.md` 回滚步骤收掉（删 Match 段、关闭 40010） |
| 39 | 确认备案接入状态（8443 带 SNI 不再被 RST） | ✅ 2026-12-08：6/6 成功，TTFB 0.10s |
| 40 | 安全组放行 443/80，关闭 8443 与 40010-40012 | ✅ 2026-12-08：公网只剩 22/80/443 |
| 41 | 新增 `/opt/edge` 统一入口（Caddy 80/443，按 Host 分发）；旧 8443 网关停用 | ✅ 2026-12-08：直连 200/301/302，证书通过 |
| 42 | 真证书：DNSPod DNS-01 泛域名 `*.example.com` + 裸域，cron 自动续期 | ✅ 2026-12-08：LE 证书，`edge-cert` 每日 04:17 |
| 43 | DNS：NS 改回 DNSPod，`@`/`www`/`*` A → `<A-IP>`，TTL 600 | ✅ 2026-12-08：4 个公共 DNS 均返回 `<A-IP>`；RDAP 确认委派 |
| 44 | 回归：门户登录、站点页、`/agent` 下载、agent 心跳 | ✅ 2026-12-08：首页 200、门户登录 200、站点子域 302、healthz 200 |
| 45 | 关闭 HTTP/3（`protocols h1 h2`） | ✅ 响应头无 `Alt-Svc: h3` |
| 46 | 停 cloudflared（配置保留，随时可回滚） | ✅ 2026-12-08：停后直连全部正常 |
| 47 | 文档收口：README/ARCHITECTURE/OPS-LOG 改成"直连 + TLS" | ✅ 2026-12-08 本节 |

**回滚**：腾讯云把 NS 改回 `beau.ns.cloudflare.com` / `irena.ns.cloudflare.com`；
`docker compose -f /opt/opengym/docker-compose.yml start cloudflared`；直连入口可保留。

**注意**：门户的对外端口是"跟随请求"的（Host 带端口就用请求的），现在只有 443 一条入口；
只有反代会吃掉端口时才需要设 `PUBLIC_PORT` 兜底。

## v1.0 完成定义（验收清单）

- [x] 互联网扫描 A：只开放 22/80/443（8443、40010-40012 已删）
- [x] `https://intranet.example.com` 需要门户密码登录才能打开（未登录跳登录页）
- [ ] 网页上新增一个内网网站 → **3 秒内**可从 `https://<slug>.example.com` 打开
- [ ] B 机重启（不登录）后 1 分钟内所有隧道自动恢复
- [ ] 拔网线 30 秒再插回：自动重连，门户卡片转绿
- [ ] 杀 agent 进程：隧道连接随之关闭，A 上端口立即释放（native 无子进程；external 靠 Job Object）
- [ ] 发布一个新版本 agent → 在更新窗口内自动完成升级，`agent.prev.exe` 保留可回滚
- [ ] 门户配置里搜不到明文密码/私钥；审计日志能查到"谁在什么时候改了哪个站点"
- [ ] 旧原型工具已停用，B 上只剩 `intranet-agent` 服务
- [x] 备案接入完成：直连入口（443 + 真证书 + DNSPod 解析）可用，cloudflared 已停（见 P6）
