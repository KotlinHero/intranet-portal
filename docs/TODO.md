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
| **上线** | 门户部署、ingress 切换、B 机安装、安全收口 | 🟡 **进行中**：门户+密码登录已上线；B 机/agent 已接入；安全组待收 |
| **直连** | 备案接入 → 甩掉 Cloudflare 的跨洋链路 | 🟡 入口已在 A 上就绪（`/opt/intranet-direct`，8443），**卡在备案接入**；见 P6 |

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
| 8 | **云厂商安全组关掉 40010** | **你** | 从公网 `curl 203.0.113.10:40010` 超时 |
| 9 | **`GatewayPorts no`**（现在 `yes` 会覆盖客户端的 `127.0.0.1` 绑定，实测过） | 你 | ✅ 2026-11-29 已改并 reload；`sshd -T` 为 `gatewayports no`；公网仅 22 |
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

## P5 文档

| # | 事项 | 状态 |
|---|---|---|
| 29 | README 的部署章节按 A 上真实路径（`/opt/intranet-portal`）重写 | ✅ 已按 `deploy/install.sh` + `/opt/intranet-portal` 重写（2026-11-29） |
| 29b | 两个新仓库**已脱敏**（占位符 + `deploy/inventory.yml` 忽略），可随时转 public | ✅ 已备好；当前仍 private |
| 30 | `CHANGELOG.md` 起步（M0–M3 回溯） | ⬜ |
| 31 | 归档 `simple-ssh-tunnel-manager`（保留作原型参考） | ✅ 已转为 private 并 archive（2026-11-28），README 顶部标注指向本仓库 |
| 32 | agent 原生 SSH（x/crypto/ssh）迁移：默认 native、external 回退 | 🟡 代码 + 进程内 sshd 集成测试完成（2026-11-29）；Win7/A 真机待验 |

---

## P6 备案接入完成后：切直连、撤 Cloudflare

**为什么做**：Cloudflare 把隧道路由到洛杉矶（`location=lax01–lax13`），实测 71 字节的
`/healthz` 也要 **1.4–3.8s**；换 `protocol: http2` 无效（p50 1.60s vs 1.57s，已回滚）。
直连入口本身是快的：**TTFB 0.10–0.13s**（门户首页 0.006s）。

**当前卡点**（2026-11-29 实测，从国内家宽）：A 上 `:8443` 对**带 SNI 的 TLS 握手**会被
重置 —— `intranet.*` 9/10、`gwxt.*` 10/10、连无关的 `example.com` 也是 9/10 被 RST；
**不发 SNI 时 5/5 成功且 0.10s**。判断是京东云侧的"域名未接入备案"核查设备按 SNI 拦截。
A 上已部署 `/opt/intranet-direct`（Caddy + 临时自签名证书 + 泛域名证书签发脚本），
外部暂时不可用；**Cloudflare 那条路一直完整可回滚**。

| # | 事项 | 验证 |
|---|---|---|
| 48 | **备案审核期间临时回退**：`xuzheng` 密码（仅限 B 机出口 IP）+ `GatewayPorts yes` + 旧客户端绑定 `0.0.0.0:40010`（旧客户端与 B 机未做任何改动） | ✅ 2026-11-30 生效：`http://<A-IP>:40010/lsehr/index.html` 200；见 `OPS-LOG.md`。**备案通过后必须按那里的回滚步骤收掉** |
| 39 | 查备案接入状态，把上面的 SNI 重置证据提给京东云（问：未接入期间是否所有端口都拦 SNI，还是只拦 80/443） | 8443 带 SNI 握手 10/10 成功 |
| 40 | 安全组放行 443、关闭 8443（顺带 P1 #8 的 40010 一起收掉） | 公网只剩 443（+受限 22） |
| 41 | Caddy 端口 8443 → 443：`sed -i 's/^:8443 {/:443 {/' /opt/intranet-direct/Caddyfile && docker compose up -d --force-recreate gateway` | `curl -sS https://intranet.kotlinhero.tech/healthz` = 200 |
| 42 | 换真证书：`CF_Token=<Zone:DNS:Edit> ./issue-cert.sh <邮箱>`（DNS-01，不占 80/443），并按 `deploy/direct/README.md` 装 cron 续期 | 浏览器不再提示证书不受信任；`openssl x509 -enddate` 90 天 |
| 43 | DNS：`*.kotlinhero.tech` 从橙云改"仅 DNS"（或 A 记录直指本机）。`intranet.` 可以先留在 CF 后面 | `dig +short gwxt.kotlinhero.tech` 返回 A 的公网 IP |
| 44 | 三条链路回归：门户登录、站点页、`/agent` 下载、agent 心跳 | 首页 200 / `gwxt` 页面 200 / `sc query intranet-agent` RUNNING |
| 45 | 关掉 Caddy 的 HTTP/3（或放行 UDP 443）：否则浏览器会先试 QUIC 再回退，白等一截 | 响应头里没有 `Alt-Svc: h3`，或 `curl --http3` 可用 |
| 46 | 观察一天后停 cloudflared（配置保留，随时可回滚） | `docker compose -f /opt/opengym/docker-compose.yml stop cloudflared` 后一切正常 |
| 47 | 文档收口：README「登录保护/部署」与 ARCHITECTURE 的入口拓扑改成"直连 + TLS"，并把 SNI 拦截这个坑写进 OPS-LOG | 文档与 A 上实际状态一致 |

**回滚**：`docker compose -f /opt/intranet-direct/docker-compose.yml down`；DNS 改回橙云。
只要 DNS 没有切成灰云，Cloudflare 通路始终可用。

**注意**：门户的对外端口是"跟随请求"的（Host 带端口就用请求的），所以 8443 和 443 两条
入口可以并存、各自跳转正确；只有在反代会吃掉端口时才需要设 `PUBLIC_PORT` 兜底。

## v1.0 完成定义（验收清单）

- [ ] 互联网扫描 A：除 sshd（可选 443）外没有对内网开放的端口
- [x] `https://intranet.example.com` 需要门户密码登录才能打开（未登录跳登录页）
- [ ] 网页上新增一个内网网站 → **3 秒内**可从 `https://<slug>.example.com` 打开
- [ ] B 机重启（不登录）后 1 分钟内所有隧道自动恢复
- [ ] 拔网线 30 秒再插回：自动重连，门户卡片转绿
- [ ] 杀 agent 进程：隧道连接随之关闭，A 上端口立即释放（native 无子进程；external 靠 Job Object）
- [ ] 发布一个新版本 agent → 在更新窗口内自动完成升级，`agent.prev.exe` 保留可回滚
- [ ] 门户配置里搜不到明文密码/私钥；审计日志能查到"谁在什么时候改了哪个站点"
- [ ] 旧原型工具已停用，B 上只剩 `intranet-agent` 服务
- [ ] 备案接入完成：直连入口（443 + 真证书 + 灰云 DNS）可用，Cloudflare 可停（见 P6）
