# AGENTS.md — intranet-portal

内网网站导航门户。**给在这个仓库里干活的 AI agent / 人看的操作手册**。产品背景与设计理由见 `docs/`。

## 一句话

按域名反向代理到 `127.0.0.1:<localPort>`（隧道由 `intranet-agent` 用 `ssh -R` 打上来的），
外加导航页、站点管理、agent 接口、二进制分发。

```
使用者 → Cloudflare → cloudflared(host 网络) → portal(127.0.0.1:9000, 密码登录)
                                    → 127.0.0.1:<localPort> → ssh -R → agent → 内网网站
```

## 常用命令

```bash
make web          # 构建前端 → internal/webui/static（go:embed 的来源，产物已入库）
make build        # 构建二进制（依赖 web 产物）
make test         # go test ./...
make vet fmt
bash scripts/smoke.sh   # 端到端自测：起假上游 + portal，16 项断言（含 agent 分发）
docker compose up -d --build
sudo ./deploy/install.sh --uplink-host <A> --base-domain <域名>   # A 上安装/升级（幂等，见 --help）
sudo ./deploy/ci-setup-a.sh --portal-key <pub> --agent-key <pub>  # A 上一次性开启 CI 自动部署（幂等；默认写 root 的强制命令密钥）
```

本地跑（`Host` 决定路由，必须带对）：

```bash
python scripts/fake-upstream.py --port 20011          # 假 Tomcat：/demo/ 按 Host 生成绝对 302
./portal.exe -listen 127.0.0.1:9000 -data /tmp/d -portal-host 127.0.0.1 -admin-token dev
curl -H 'Host: demo.example.com' http://127.0.0.1:9000/demo/index.html
```

## 目录

```
cmd/portal/          启动、优雅退出、-healthcheck、请求日志
internal/sites/      清单（校验/原子写/mtime 热加载）+ target 白名单
internal/proxy/      按 Host 分发、Host 透传、Location 改写、连接中页面
internal/probe/      TCP 探活（3s 缓存）
internal/webui/      门户自身 mux + 内嵌前端（static/ 由 Vite 生成）+ /agent 部署页与下载
internal/admin/      站点 CRUD（登录会话或 X-Admin-Token）
internal/agents/     agent 登记表（心跳只放内存）
internal/agentapi/   desired 长轮询 / status / register / 二进制分发
internal/agentdist/  data/agent/ 目录里的版本扫描与 sha256
internal/audit/      变更审计（JSONL）
web/                 Vite + React + TS（产物写入 internal/webui/static）
.github/workflows/   CI：PR 跑 vet/test + 前端产物一致性；合 main 自动部署到 A
deploy/ci-deploy.sh        A 侧：收源码 tar → 构建 → 健康检查 → 失败回滚（装到 /usr/local/bin）
deploy/ci-agent-receive.sh A 侧：收 agent exe → 校验文件名 → 落 data/agent（装到 /usr/local/bin）
deploy/ci-setup-a.sh       A 侧一次性配置：deploy 用户 + 强制命令 + sudoers
```

## 脱敏约定

仓库里的 IP / 域名 / 隧道 ID / 站点名**一律用占位符**：`203.0.113.0/24`、`198.51.100.0/24`
（RFC 5737 文档地址段）、`example.com`（保留域名）、`11111111-…`（隧道 ID）。
真实值只写在 `deploy/inventory.yml`（已 gitignore）。**不要把真实值写进代码、文档、测试或提交信息。**

## 硬规则（改了会出事）

1. **只反代清单里存在的 slug**，非 `*.<base-domain>` 的 Host 一律 404 —— 不然就是开放代理。
2. **`Host` 必须原样透传给上游**。老系统（Tomcat/Apache-Coyote）用它生成 302；改成 `127.0.0.1:port` 会让用户被甩回内网地址。
3. **回程 `Location` 只改写两类**：`http→https`、`上游地址→对外域名`。别做通用重写，会破坏应用自身跳转。
4. **不设 `WriteTimeout`**，`FlushInterval: -1`：导出大文件/长轮询/SSE 不能被切断。
5. **portal 不做 TLS，只绑回环**。`LISTEN` 改成 `0.0.0.0` 等于把管理接口裸奔（启动会打印警告）。
6. **令牌/凭据失败即关闭（fail-closed）**：`AGENT_TOKEN` 为空时 agent 接口返回 503；
   管理接口在「`ADMIN_TOKEN` 为空且密码登录没启用」时返回 503（两者都没有才禁用，
   有其一即可用），不要"默认放行"。
   **会话方式必须做同源校验**（`internal/admin.sameOrigin`）：Cookie 域是 `.<base-domain>`，
   任何一个站点子域被攻陷都能发起同站写请求，跨源写一律 403。
7. **`target` 只能是内网地址**（RFC1918/CGNAT/ULA）。拒绝回环、`169.254.*`、公网 —— 否则这个接口就是内网探测器。
8. **写清单必须 bump `revision`** 并触发 `notifier.Bump()`，agent 的长轮询靠它。写文件用原子替换（temp + rename）。
9. **长轮询语义**：不带 `wait` = 立即返回（首次同步要快）；带 `wait` 才挂起，上限 `LongPollMax`。
10. **`authorized_keys` 只改托管段**（`# BEGIN intranet-portal managed` … `# END`），手工密钥必须保留。
11. **门户和所有站点子域都受会话保护**（`PORTAL_PASSWORD`）：只有 `/healthz`、`/api/agent/*`
    和 `/api/admin/*` 豁免。后两者分别用 `AGENT_TOKEN` / （登录会话或 `X-Admin-Token`）把关（fail-closed），
    不要给其他路径开豁免。`/agent`（部署页 + exe 下载）**故意不豁免** —— 下载物里
    展示着 `AGENT_TOKEN`，匿名可达等于把令牌发出去。`internal/proxy/auth_test.go`
    的 `TestAgentDownloadRequiresLogin` 锁着这条。

## 坑（都踩过）

- **`-healthcheck` 必须自带 `Host: <portalHost>`**：路由器按 Host 分发，不带就是 404。
- **前端产物是提交进仓库的**（`internal/webui/static/`），`go:embed` 需要它存在；改前端后必须 `make web` 再提交，否则二进制里是旧页面。
- **Vite `outDir` 指向 `../internal/webui/static`**，`emptyOutDir: true` 会把旧 hash 资源清掉。
- **测试里别断言文件权限 0600**：Windows 上 `os.Chmod` 只映射只读位。`runtime.GOOS != "windows"` 时再断言。
- **npm 需要放行 esbuild 的 postinstall**（npm 11 的 allow-scripts），否则 `vite build` 找不到原生二进制。
- **`data/` 必须可写**：M1 起网页要写 `sites.json` / `audit.log` / `agents.json`，compose 里不能再挂 `:ro`。
- **写 `authorized_keys` 需要容器对目标目录有写权限**，所以 compose 默认 `user: "0"`；只在本机回环上服务，风险可控。
- **本机 `curl -d` 发中文**在 GBK 控制台会把名字写坏；测 UTF-8 用 `--data-binary @file`。
- **`pkill -f portal` 会杀掉承载命令的 shell**（命令行里含同样字符串）；按端口找 PID。
- **`ci-deploy.sh` / `ci-agent-receive.sh` 装到 `/usr/local/bin` 后不随仓库更新**：这是有意为之
  （sudoers 只放行两个固定绝对路径，合并进来的代码不能改 root 侧脚本）。改了它们必须重跑
  `deploy/ci-setup-a.sh`，否则 A 上跑的还是旧逻辑。
- **反代的上游连接很贵，绝不能用默认 Transport**：站点机的连接在 SSH 之上，新建一次要
  0.4–4.8 秒（SSH channel + agent 拨内网 target），复用热连接只要 50ms。Go 默认
  `MaxIdleConnsPerHost=2`，浏览器并发 6 条时 4 条每次请求都重连 —— 表现为"换成门户反代
  后明显变慢"。`upstreamTransport` 设了 64/120s，测试 `TestUpstreamTransportKeepsConnectionsWarm` 钉住。
- **真正的瓶颈是隧道带宽，不是 RTT**：B 的出口实测 35–76 KB/s（并行 3 条反而只有 30 KB/s，
  重传/乱序很高）。而医院老系统把 `ext-all.js` 按 `application/octet-stream` 发出去，
  Tomcat 的压缩白名单里没有它 —— 717 KB 原样过隧道要 20 秒。所以门户侧加了两层
  （`internal/proxy/compress.go`、`cache.go`）：上游没压的按扩展名兜底 gzip；静态资源
  进程内缓存 + 把上游的 `no-store` 改写成 `private,max-age`（`STATIC_CACHE_TTL`，默认 30m，0=关）；
  客户端支持 `br` 时用 brotli 代 gzip（`COMPRESS_BROTLI=0` 关），内容哈希 URL 用更长的
  `STATIC_CACHE_IMMUTABLE_TTL`（默认 168h）。**但 2026-12-14 实测：agent 侧先 gzip 之后，门户这一层
  br 基本不再触发，别再按「再省 15–20%」做预算**；缓存那一层仍然有效（健管登录页热访 9.4 s → 0.4 s）。
  HTML 和 `Range` 请求不缓存。Caddy 的 `encode` 只压 `Caddy→浏览器` 那一段，对隧道没用。
  **2026-12-12 起，真正省隧道字节的压缩在站点机侧**（`intranet-agent/internal/compressproxy`，
  默认开）：B 上先把文本响应 gzip 再进 `ssh -R`，压缩比 2–5x；门户看到的已是
  `Content-Encoding: gzip`，`compressWriter` 会跳过、`cache.go` 照常缓存这种响应。
  门户这两层仍然有用（A→浏览器、第二次访问），别删；也不要改成"解压后再压"。
  改这两块必须跑 `go test ./internal/proxy/`（压缩/缓存/304 都有用例）。
- **老系统会把内网地址写进正文**：门户只改写 `Location`，页面里的 `http://192.168.x` / 同步
  `<script>` 原样交给浏览器 —— 访问者不在那个网段就挂到 TCP 超时（实测 20 秒级，脚本还阻塞解析）。
  站点可以配 `csp`（`internal/proxy/csp.go`）让浏览器提前拦掉：只作用于 HTML、默认关闭、按站点开。
  **放行清单要显式写**（本机 C-Lodop 的 `http://localhost:8000/18000` 不能一起打死，否则打印失效）。
  2026-12-14 已在 `phis`（HIS）和 `jkgl`（健管）开启：HIS 首屏 DCL 22.0 s → 2.8 s；代价是内网
  地址上的功能（HIS 的 `PASSTools` 控件、健管的 IM/头像）在浏览器里直接消失，HIS 打印要现场复核。
  策略全文与回退方式见 `docs/API.md`。
- **`authorized_keys` 的属主/权限会让 sshd 直接拒绝认证**：portal 在容器里以 root 写这个文件，
  而宿主机 sshd 是以 `tunnel` 身份读的 —— root:root 0600 会让它报
  `Could not open user 'tunnel' authorized keys: Permission denied`，agent 那边只看到
  `unable to authenticate ... [none publickey]`。现在写成 0644 并把属主对齐目录（tunnel），
  测试 `TestAuthorizedKeysIsReadableBySSHD` 钉住权限位。
- **`docker compose up -d` 不保证换上新镜像**：镜像 tag 一直是 `:latest`，配置没变时
  Compose 判定"无需变更"，容器继续跑旧镜像（实测：构建成功、`StartedAt` 没变）。
  `deploy/ci-deploy.sh` 因此在部署后比对镜像 ID，不一致就 `--force-recreate` 并重新等健康检查。
- **手动更新只按 agent 上报的 `arch` 选包**：给 386 机器发 amd64 的 exe 会让它永远起不来，
  而回滚逻辑在新 exe 里、根本跑不到 —— 只能去现场改名。所以 `/agent` 页在架构未知 /
  多台未知时故意不给按钮；`force` 只跳过维护窗口，不跳过 sha256。更新请求落
  `data/agent_updates.json`（0600），2 小时超时，可取消，动作写审计。
- **CI 的版本号只能是 `0.4.<run_number>` 或 tag**：`agentdist.CompareVersions` 只比前三段数字、
  后缀按字典序，`0.4.0-dev.9` 会被判成比 `0.4.0-dev.12` 新 → agent 永远不升级。
- **出现第一个第三方依赖后，A 上的 `go mod download` 必须走国内 proxy**：官方镜像默认
  `proxy.golang.org`，在 A 上是 `dial tcp ...: i/o timeout`（2026-12-14 引入 brotli 时部署失败并
  自动回滚）。`Dockerfile` 里已固定 `GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct`，
  需要换源时用 `--build-arg GOPROXY=...`；加依赖不用再动这处。

## 测试要求

- 改 `proxy`：跑 `scripts/smoke.sh`，并补 `internal/proxy/proxy_test.go` 的改写用例。
- 改 `sites`/`admin`/`agentapi`/`agentdist`：必须有表驱动单测；校验、幂等、冲突码（400/401/404/409/503）都要覆盖。
- 改长轮询：验证"变更被唤醒"和"超时返回"两个方向（`agentapi_test.go` 有范例）。
- 改 `/agent` 部署页或下载：补 `internal/webui/agentdl_test.go`（产物为空 / 架构回落 / 404 /
  在线与离线 agent 的渲染），并**不要**动 `authExempt` —— 要动就先改硬规则 #11。

## 提交

中文提交信息，`type(scope): 摘要` + 若干 bullet 说明**为什么**。不要提交 `portal.exe`、`web/node_modules`。
文档改动与代码改动可以同一提交，但要在信息里点明。

## 文档索引

`docs/README.md` 是入口。硬性要求：改了协议/端口/安全模型，同步更新 `docs/API.md` 或 `docs/ARCHITECTURE.md`，
并在 `docs/TODO.md` 里勾掉对应条目。历史决策见 `docs/ADR-0001.md`、`docs/ADR-0002.md`。
