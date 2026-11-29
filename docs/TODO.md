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
| **上线** | 门户部署、ingress 切换、B 机安装、安全收口 | 🟡 **进行中**：门户已部署，Access/ingress/安全收口待做 |

---

## P0 上线门户（阻塞一切）

| # | 事项 | 谁 | 验证 |
|---|---|---|---|
| 1 | A 上建 `/opt/intranet-portal/{docker-compose.yml,.env,data/}`，`.env` 填 `ADMIN_TOKEN`/`AGENT_TOKEN`/`UPLINK_HOST`/`AUTHORIZED_KEYS_DIR`（可用 `deploy/install.sh`） | 我 | ✅ 2026-11-29 用 install.sh 完成；`docker compose config` 通过 |
| 2 | 构建并起容器（首次在 A 上 `build`，之后走镜像） | 我 | ✅ 2026-11-29 镜像 16.8MB；`compose ps` healthy；`-healthcheck` 0；公网 `/healthz` 200 |
| 3 | cloudflared ingress：门户域名 + `*.example.com` → `127.0.0.1:9000`（替换现在 `demo → 40010` 那条） | 我 | `cloudflared tunnel ingress rule <url>` 命中预期规则；门户域名待定（`nav` 已接 9000，`intranet` 有 DNS 但无规则） |
| 4 | 重启 cloudflared（全站 2–5s 中断） | 我 | `curl -I https://stack.example.com` 与 `https://example.com` 仍 200 |
| 5 | 配 Cloudflare Access：`intranet.example.com` Allow 两个邮箱；`/api/agent/*` 用 Service Token | 你（需 API Token）或给 token | 无痕窗口访问 `https://intranet.example.com` 要求登录 |
| 6 | 删掉导致 521 的通配 `*` A 记录（已有 `demo`/`nav` 的 CNAME） | 你 | 随机子域解析到 tunnel，不再 521 |
| 7 | 备份上定时任务（`deploy/backup.sh` + crontab） | 我 | ✅ 2026-11-29 `/etc/cron.d/intranet-portal-backup`（03:30）；手动跑出 `data-*.tar.gz` |

## P1 安全收口（A 服务器）

| # | 事项 | 谁 | 验证 |
|---|---|---|---|
| 8 | **云厂商安全组关掉 40010** | **你** | 从公网 `curl 203.0.113.10:40010` 超时 |
| 9 | **`GatewayPorts no`**（现在 `yes` 会覆盖客户端的 `127.0.0.1` 绑定，实测过；2026-11-29 复查仍为 `*:20241`） | 你 | `ss -ltn \| grep <隧道端口>` 只出现 `127.0.0.1:` |
| 10 | `PasswordAuthentication no` + 装 `fail2ban`（22 端口在被爆破，见 OPS-LOG） | 你 | `journalctl -u ssh` 不再有 `Failed password` 洪流 |
| 11 | 确认 `tunnel` 账号的 `authorized_keys` 由 portal 托管（托管段存在、权限 600、属主 tunnel） | 我 | `head -3 /home/tunnel/.ssh/authorized_keys` 见 `# BEGIN intranet-portal managed` |
| 12 | （可选）sshd 换高位端口 + 安全组只放行你的出口 IP | 你 | 旧端口不可连 |

## P2 客户端上线（B 机，Win7）

| # | 事项 | 谁 | 验证 |
|---|---|---|---|
| 13 | **确认 B 机有管理员权限**（没有则 `install` 只能退化成启动项，重启后需人工登录） | **你** | `whoami /groups` 含 Administrators |
| 14 | 装 agent：`keygen` → 填两组 token → `init` → `install` | 你/我远程指导 | `intranet-agent check` 全绿；`sc query intranet-agent` RUNNING |
| 15 | 停掉旧的 PyInstaller 工具（否则两个进程抢同一端口） | 你 | B 上无 `SSH-Tunnel-Manager.exe` |
| 16 | 在门户网页把现有医院系统登记为站点（`slug=demo`、target `192.168.1.10:8080`、entryPath `/demo/index.html`） | 我 | 卡片变绿；`https://demo.example.com/demo/index.html` 可打开 |
| 17 | 观察 24h：断线重连、agent 心跳、日志轮转 | 我 | 门户卡片无长时间离线；`logs` 无异常堆积 |

## P3 待验证假设（可能改设计，不阻塞上线）

| # | 假设 | 怎么验 | 不成立怎么办 |
|---|---|---|---|
| V1 | Cloudflare Access 支持通配主机，且更具体的主机（Bypass）优先 | 建 `*.example.com` + `stack.` Bypass 后用无痕窗口分别访问 | 退回"每站点建一个 Access 应用"（portal 用 CF API 自动建） |
| V2 | 医院系统不需要 IE/ActiveX 插件 | 真实账号在 Chrome/Edge 走完登录 + 一个业务操作 | 该站点只能走"直连模式"（SOCKS），导航方案对它失效 |
| V3 | Cloudflare 100s 响应上限不影响导出/长同步 | 实测一次大文件导出 | 为这类操作提供直连入口 |
| V4 | Win7 的 Git Bash ssh 支持 `accept-new` / `ExitOnForwardFailure` / 多 `-R` | M2 已在本机 Git Bash 验证通过；B 机装机时再确认一次 | 降级参数或换 ssh 实现 |
| V5 | B 机可长期常驻（不休眠、不重启） | 观察一周 | 电源计划设为"从不睡眠"；必要时换小主机 |

## P4 代码遗留 / 技术债

| # | 事项 | 优先级 | 说明 |
|---|---|---|---|
| 18 | 导航页显示 agent 上下线（现在只有探活 up/down） | 中 | `/api/sites` 未包含心跳；`agents.Registry.AllStatus()` 已有，接上即可 |
| 19 | 「活动」页（`/api/admin/audit` 已有接口，前端没做） | 中 | 1–2 人场景可先用 curl 看 |
| 20 | `minSupported` 只下发不强制 | 低 | 需要 agent 侧判断并进入 `Failed` |
| 21 | 站点级 `headers` 已生效，但 `reserved`（逐站点改写规则）仍未使用；`Location` 的域名替换分支未覆盖非常规跳转 | 低 | 等真实站点出问题再补 |
| 22 | `audit.log` 无轮转 | 低 | 变更极少，年增长可忽略 |
| 23 | agent 未写 Windows 事件日志（只有文件） | 低 | 服务启停/致命错误进 Application 日志 |
| 24 | agent 无单实例保护（两个进程会抢端口） | 低 | 加命名 Mutex |
| 25 | 镜像版本化 + GHCR（`ghcr.nju.edu.cn` 镜像源） | 中 | 现在只有"本地 build"路径，回滚靠 `git` |
| 26 | GitHub Actions：`go vet/test` + `docker build` + agent 双架构构建 | 中 | 目前全靠本机 |
| 27 | `deploy/install.sh`：把 P0 的第 1/2/7 步脚本化 | 中 | 脚本已就绪（同步 HEAD/.env/构建/健康检查/备份 cron），待 A 上实跑 |
| 28 | 门户自身升级流程（`compose pull && up -d` + 回滚 tag） | 低 | 与 agent 更新解耦，手工触发 |

## P5 文档

| # | 事项 | 状态 |
|---|---|---|
| 29 | README 的部署章节按 A 上真实路径（`/opt/intranet-portal`）重写 | ✅ 已按 `deploy/install.sh` + `/opt/intranet-portal` 重写（2026-11-29） |
| 29b | 两个新仓库**已脱敏**（占位符 + `deploy/inventory.yml` 忽略），可随时转 public | ✅ 已备好；当前仍 private |
| 30 | `CHANGELOG.md` 起步（M0–M3 回溯） | ⬜ |
| 31 | 归档 `simple-ssh-tunnel-manager`（保留作原型参考） | ✅ 已转为 private 并 archive（2026-11-28），README 顶部标注指向本仓库 |

---

## v1.0 完成定义（验收清单）

- [ ] 互联网扫描 A：除 sshd（可选 443）外没有对内网开放的端口
- [ ] `https://intranet.example.com` 需要 Cloudflare Access 登录才能打开
- [ ] 网页上新增一个内网网站 → **3 秒内**可从 `https://<slug>.example.com` 打开
- [ ] B 机重启（不登录）后 1 分钟内所有隧道自动恢复
- [ ] 拔网线 30 秒再插回：自动重连，门户卡片转绿
- [ ] 杀 agent 进程：ssh 子进程随之退出，A 上端口立即释放（Job Object）
- [ ] 发布一个新版本 agent → 在更新窗口内自动完成升级，`agent.prev.exe` 保留可回滚
- [ ] 门户配置里搜不到明文密码/私钥；审计日志能查到"谁在什么时候改了哪个站点"
- [ ] 旧原型工具已停用，B 上只剩 `intranet-agent` 服务
