# intranet-portal

内网网站导航门户：**一个域名进来看清单，点卡片直接访问内网系统**。
隧道由另一侧的 `intranet-agent`（跑在内网 Windows 机器上）用 `ssh -R` 打到本机回环端口，本服务只负责
**按域名反代 + 导航页 + 在线状态**。

```
使用者 ──https(443)──▶ Caddy edge ──▶ portal(密码登录) ──▶ 127.0.0.1:<port> ──ssh -R──▶ agent ──▶ 内网网站
```

> 2026-12-08 起入口改为 443 直连（`/opt/edge`，Caddy + Let's Encrypt），
> Cloudflare 隧道已停但保留回滚；历史方案见 `docs/ARCHITECTURE.md` 与 `docs/OPS-LOG.md`。

## 当前进度

| 阶段 | 内容 | 状态 |
|---|---|---|
| **M0** | 反代 + 手写 `sites.json` + 内嵌导航页 + 探活 + 热加载 | ✅ 已完成 |
| **M1** | React 导航页 + 网页增删改站点 + 端口自动分配 + 审计 + 目标地址白名单 | ✅ 已完成 |
| **M2** | `/api/agent/desired`（长轮询）、`/status`、`/register`（写 A 的 authorized_keys）；agent 侧调和循环 | ✅ 已完成 |
| **M3** | 自动更新（二进制分发 + 校验 + 替换 + 回滚）、备份脚本、发布脚本 | ✅ 已完成（线上部署待做） |

M0 已在本机用假上游验证过：Host 透传、上游 302 改写为 https、根路径跳入口、未知 Host 404、
停用/上游不可达 503、清单热加载、`-healthcheck`。

**并已在 A 上用真实内网系统（某内网业务系统）验证**：经 portal 取到 200 且页面字节数与直连一致；
上游 302 被改写为 `https://demo.example.com/demo/index.html`（`Server: Apache-Coyote/1.1` 证明仍是真实 Tomcat）。

## 本地跑起来

```bash
# 1. 假上游（模拟 Tomcat：/demo/ 会按 Host 生成绝对 302）
python scripts/fake-upstream.py --port 20011

# 2. 门户
mkdir -p /tmp/m0data && cp data/sites.example.json /tmp/m0data/sites.json
go run ./cmd/portal -listen 127.0.0.1:9000 -data /tmp/m0data \
                   -base-domain example.com -portal-host intranet.example.com

# 3. 验证
curl -s -H 'Host: intranet.example.com' http://127.0.0.1:9000/api/sites
curl -si -H 'Host: demo.example.com' http://127.0.0.1:9000/demo/
```

`Host` 决定一切，所以本地调试**必须带 `-H 'Host: ...'`**，用浏览器则需要 `hosts` 或者走 A 上的 443 入口。

## 配置（环境变量）

| 变量 | 默认 | 说明 |
|---|---|---|
| `LISTEN` | `127.0.0.1:9000` | **只绑回环**；不做 TLS，前面必须有 Caddy 入口（`/opt/edge`） |
| `DATA_DIR` | `./data` | `sites.json` 所在目录 |
| `BASE_DOMAIN` | `example.com` | 站点域名后缀 |
| `PORTAL_HOST` | `intranet.example.com` | 门户自身域名（含导航页/API/healthz） |
| `PUBLIC_SCHEME` | `https` | 对外协议，用于改写 `Location` |
| `PUBLIC_PORT` | 空 | 对外端口；留空=协议默认。**一般不用设**：请求 Host 自带端口时以请求为准；443 入口的 Host 无端口。只有反代把端口吃掉了才需要它兜底 |
| `LOG_LEVEL` | `info` | `debug`/`info`/`warn`/`error` |
| `ADMIN_TOKEN` | 空 | 管理接口令牌；**为空则管理接口禁用（503）** |
| `AGENT_TOKEN` | 空 | agent 接口令牌；**为空则 agent 接口禁用（503）** |
| `PORTAL_PASSWORD` | 空 | 门户访问密码；**compose 里必填**。为空时登录保护不启用（启动会告警） |
| `SESSION_SECRET` | 空 | 会话签名密钥；留空则由密码 + 门户域名派生 |
| `AUTH_SESSION_TTL` | `168h` | 登录会话有效期 |
| `AUTH_COOKIE_DOMAIN` | `.BASE_DOMAIN` | 会话 Cookie 作用域；local/IP 访问时留空 |
| `UPLINK_USER` / `UPLINK_HOST` / `UPLINK_PORT` | `tunnel` / 空 / `22` | 下发给 agent 的 ssh 上行目标（A）；host 为空时 `/desired` 返回 500 |
| `UPLINK_HOST_KEYS` / `UPLINK_HOST_KEYS_FILE` | 空 / `<data>/uplink_host_keys` | A 的 SSH host key，随 `desired` 下发给 agent 写 `known_hosts`（避免 TOFU）；install.sh 会从 `/etc/ssh/ssh_host_*_key.pub` 自动收集到该文件 |
| `AUTHORIZED_KEYS_DIR` | `/home/tunnel/.ssh` | 宿主机上 tunnel 的 `.ssh` 目录；容器内挂到 `/home/tunnel/.ssh`，portal 在其中维护 `authorized_keys` 托管段 |
| `AGENT_DIST_DIR` | `<data>/agent` | agent 二进制目录（自动更新用） |
| `AGENT_UPDATE_MODE` | `auto` | `auto` 下发更新 / `hold` 暂停全部自动更新 |
| `AGENT_MIN_SUPPORTED` | 空 | 仅下发给客户端的"最低支持版本"提示 |
| `PORT_MIN` / `PORT_MAX` | `20000` / `29999` | 站点端口分配区间（迁移历史端口或本地验证时可临时调整） |

## 部署（A 服务器）

在 A 上先 `git clone` 本仓库（放哪里都行，脚本会把 HEAD 同步到 `/opt/intranet-portal`）。
`deploy/install.sh` 把 P0 的第 1/2/7 步串起来（Linux + Docker + compose v2，幂等）：

```bash
sudo ./deploy/install.sh --uplink-host 203.0.113.10 --base-domain example.com
sudo ./deploy/install.sh --with-backup-cron        # 需要 root：装每日 03:30 备份
./deploy/install.sh --status                       # 容器状态 + 健康检查
./deploy/install.sh --dry-run --uplink-host ...    # 只打印计划，不落盘
```

它做四件事：同步 git HEAD 到 `/opt/intranet-portal` → 生成 `.env`（随机令牌、600）→
`docker compose build && up -d`（host 网络是必须的：要访问宿主回环上的隧道端口）→
等 `/portal -healthcheck` 通过。已有 `.env` 不会被覆盖；升级时改完代码重跑即可。

`authorized_keys` 通过 `${AUTHORIZED_KEYS_DIR}`（默认 `/home/tunnel/.ssh`）挂进容器，
portal（root）只改其中的托管段 —— 不挂载的话 register 只会写进容器自己的只读层。

A 的 SSH host key 由 `data/uplink_host_keys`（或 `UPLINK_HOST_KEYS`）提供，portal 启动时读取；
改完这个文件要 `docker compose restart portal`（或重跑 `deploy/install.sh`）才生效。

入口侧现在由 A 上的 `/opt/edge` 负责（Caddy 80/443，按 Host 分发）；原
`deploy/cloudflared-ingress.yml` 仅作历史保留。

## 安装站点机上的 agent（Win7）

登录门户后打开 **`https://<门户域名>/agent`**（首页右上角「部署 agent」也是这个地址）。

1. 选架构：**拿不准就选 32 位**（`386` 版在 64 位 Windows 上一样能跑；64 位版在 32 位系统上只会弹
   "不是有效的 Win32 应用程序"）。
2. 点下载 —— 拿到的是**一个 exe**，就是 agent 本体，和自动更新下发的是同一个文件。
3. 双击它：会弹出一个终端窗口，依次问门户地址、`AGENT_TOKEN`（页面上折叠展示，可直接复制）、
   数据目录，然后自动完成：生成密钥 → 复制到 `C:\ProgramData\intranet-agent` →
   写 `agent.json` → 诊断（拉期望状态 + SSH 握手）→ 注册并启动服务。非管理员会先弹 UAC 提权。
4. 刷新门户首页，顶栏出现 `B-PC v0.4.0 · 3 秒前` 就说明通了。

重复双击是安全的：密钥和配置会被保留，服务会被重启（改密码/升级就用这个方式）。
静默安装（无控制台、脚本里跑）：

```bat
intranet-agent.exe setup --portal https://intranet.example.com --agent-token <T> --yes
```

新增站点时**不需要**填 agentId：站点会下发给每台在线的 agent，单站点机部署下等价于自动认领。

## 自动构建与部署（GitHub Actions）

合并 PR 到 `main` 后会自动上线，不需要登 A：

```
PR                → gofmt / go vet / go test + "web/ 与 internal/webui/static 是否同步"
合并到 main        → 打包 HEAD ──ssh──▶ A：换源码 → 构建镜像 → 重启 → 60s 健康检查
                    失败则自动切回上一个镜像（intranet-portal:rollback），workflow 变红
```

`intranet-agent` 仓库同一套机制：合并后构建 amd64+386 并把 exe 推进
`A:/opt/intranet-portal/data/agent/`，门户 `/agent` 页面与自动更新立刻可见。

### A 上一次性配置（约 2 分钟）

```bash
# 在任意一台可信机器上生成两把 CI 专用的 ed25519 密钥（不要复用你的登录密钥）
ssh-keygen -t ed25519 -C portal-ci -f /tmp/portal-ci -N ''
ssh-keygen -t ed25519 -C agent-ci  -f /tmp/agent-ci  -N ''

# 传到 A 并执行（幂等，可重复跑）
scp /tmp/portal-ci.pub /tmp/agent-ci.pub A:/tmp/
ssh A 'sudo /opt/intranet-portal/deploy/ci-setup-a.sh --portal-key /tmp/portal-ci.pub --agent-key /tmp/agent-ci.pub'
```

它把 `deploy/ci-deploy.sh` / `deploy/ci-agent-receive.sh` 装到 `/usr/local/bin`，并把两把公钥
绑成**强制命令**（`command="…"`，没有命令执行能力）。两种模式：

- **默认 `--user root`**：写进 root 的 `authorized_keys`，不依赖 sudo（A 上没装 sudo 时用这个）；
- `--user deploy`：建一个无密码用户 + `/etc/sudoers.d/intranet-portal-ci`（只放行那两个绝对路径）。

### 两个仓库的 GitHub 设置

| 类型 | 名称 | 值 |
|---|---|---|
| Secret | `DEPLOY_HOST` | A 的公网地址 |
| Secret | `DEPLOY_USER` | `root`（或 `--user` 指定的用户名） |
| Secret | `DEPLOY_SSH_KEY` | `/tmp/portal-ci`（portal 仓库）、`/tmp/agent-ci`（agent 仓库）的**私钥全文** |
| Secret | `DEPLOY_KNOWN_HOSTS` | `ssh-keyscan -t ed25519 <A>` 的输出 |
| Variable | `PORTAL_URL`（仅 agent 仓库） | `https://<门户域名>`，编进 exe 当默认值 |
| Variable | `DEPLOY_ENABLED`（可选） | 设为 `false` 可一键停自动部署，不用改代码 |

### 注意

- **auto-deploy 脚本以 root 运行在 A 上**：合并进 main 的 `deploy/install.sh` 会被以 root 执行
  （要它构建镜像、重启容器）。因此 `main` 必须开分支保护、CI 必过、PR 要评审。
- 装在 `/usr/local/bin` 的那两个脚本**不随仓库更新**（sudoers 只放行固定路径，是有意的）。
  改了它们必须回 A 重跑 `sudo ./deploy/ci-setup-a.sh`。
- 失败看 `/var/log/portal-deploy.log` 与 `/var/log/agent-receive.log`，或
  `docker compose -f /opt/intranet-portal/docker-compose.yml logs --tail=100 portal`。

## 登录保护

门户**不依赖 Cloudflare Access**：自带一个密码登录页（服务端渲染，无前端依赖）。

- 登录成功后下发 HMAC 签名的会话 Cookie（`HttpOnly` / `Secure` / `SameSite=Lax`），
  默认作用域 `.<BASE_DOMAIN>`，因此**门户和所有站点子域共用一次登录**。
- 未登录访问门户 → 跳 `/login`；访问站点子域 → 同样跳门户登录，登录后回原地址。
- 豁免路径只有三个：`/healthz`（容器自检）、`/api/agent/*`（`AGENT_TOKEN`）、
  `/api/admin/*`（登录会话或 `X-Admin-Token`），后两者 fail-closed。
  部署页 `/agent` 与下载 `/agent/download` **不在豁免之列**（页面里展示着 `AGENT_TOKEN`）。
- 管理接口：**登录后即可增删站点**，网页不再需要输入管理令牌；`X-Admin-Token` 保留给
  脚本/curl（`ADMIN_TOKEN` 为空时仍可只用登录会话）。会话方式的写请求会做同源校验，
  跨源（含其它站点子域）一律 403 —— Cookie 作用域是整个 `.<base-domain>`。
- 同一 IP 15 分钟内失败 5 次 → 封 15 分钟；改 `PORTAL_PASSWORD` 或 `SESSION_SECRET` 会让所有会话立即失效。
- 密码存在服务器 `.env`（600）；安装时随机生成，可用 `sudo grep PORTAL_PASSWORD /opt/intranet-portal/.env` 查看。

## 相关仓库与文档

- 客户端：`intranet-agent`（Win7 上的常驻服务，Go 1.20 单 exe，无 GUI；默认进程内 SSH，不依赖 Git for Windows）
- 文档索引：`docs/README.md` —— 系统设计、场景复盘、ADR、API 契约、运维记录
- **未完成事项**：`docs/TODO.md`（上线步骤 / 安全收口 / 待验证假设 / 技术债 / v1.0 验收清单）
- 仓库内的 agent/人协作约定：`AGENTS.md`
- **真实基础设施清单**：`cp deploy/inventory.example.yml deploy/inventory.yml` 后填值（后者已 gitignore，不进仓库）

## 设计要点

- **只反代清单里存在的 slug**，其他 Host 一律 404 —— 不做开放代理。
- **Host 原样透传**给上游：老系统（Tomcat/Apache-Coyote）靠它生成 302；否则会跳回内网 IP。
- **回程 `Location` 改写**：`http://` 升级为 `https://`、上游地址换成对外域名。
- **不设 WriteTimeout**：导出大文件/长轮询不能被切断；`FlushInterval=-1` 保证流式。
- **健康检查用二进制自带子命令**：distroless 里没有 curl/wget。
- 详见 `docs/ADR-0001.md`。

## 发布新版本 agent

```bash
# 在 agent 仓库：把门户地址编进默认值（安装时少问一个问题）
PORTAL=https://intranet.example.com make build      # amd64
PORTAL=https://intranet.example.com make build386   # 32 位 Win7 也要发

./deploy/publish-agent.sh 0.3.1            # amd64
ARCH=386 ./deploy/publish-agent.sh 0.3.1   # 32 位 Win7 也要发
```

同一份产物有两个出口：agent 的自动更新，和门户 `/agent` 页面上的**首次安装下载**。

portal 扫描 `data/agent/` 后自动下发；agent 在下一个更新窗口（默认 02:00–05:00）
下载、校验 sha256、改名替换、退出，由服务管理器拉起新版本。失败两次自动回滚。
详见 `docs/ADR-0002.md`。

## 备份

```bash
./deploy/backup.sh          # tar ./data → /root/intranet-portal-backups，保留 14 份
```

## 自测

```bash
bash scripts/smoke.sh     # 起假上游 + portal，12 项断言（反代/改写/隔离/故障）
go test ./...             # 单元测试：Location 改写、清单校验、原子写、
                          #          管理接口（鉴权/端口分配/revision/审计）、目标地址白名单
```

M1 的界面已在真实浏览器里走通：新增站点 → 卡片出现（离线/端口未监听）→ 停用 →
编辑（target 预填、slug 只读）→ 保存 → 删除（确认框）→ 空态。

## License

MIT —— 见 [LICENSE](LICENSE)。
