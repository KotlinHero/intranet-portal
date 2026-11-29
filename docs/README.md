# 文档索引

| 文档 | 内容 | 什么时候看 |
|---|---|---|
| [ARCHITECTURE.md](ARCHITECTURE.md) | **系统设计总纲**：两个项目的职责边界、拓扑、契约、配置归属、使用流程、决策清单（已定/待定/待验证） | 动手前必读；有疑问先查这里 |
| [SCENARIO-REVIEW.md](SCENARIO-REVIEW.md) | 真实场景复盘：为什么"站点侧出站 + 公网侧终结"是唯一解，为什么不做 frp/VPN/Cloudflare Tunnel，Win7 上的二进制兼容规律 | 想改方案时先读，避免重复论证 |
| [PORTAL-DESIGN.md](PORTAL-DESIGN.md) | 门户的早期设计与**对真实站点 `demo` 的实测记录**（Host/302/备案拦截、页面相对路径、IE 插件风险） | 排查某个站点为什么反代不正常时看 |
| [ADR-0001.md](ADR-0001.md) | 关键决策记录：门户兼反代、声明式 agent、每站点一条 ssh、host 网络、平级域名 | 想知道"为什么这么设计" |
| [ADR-0002.md](ADR-0002.md) | 关键决策记录：agent 自动更新用"改名 + 退出 + 服务管理器重启" | 想了解自动更新 |
| [ADR-0003.md](ADR-0003.md) | 关键决策记录：门户内置密码登录，替代 Cloudflare Access | 想了解认证模型 |
| [ADR-0004.md](ADR-0004.md) | 关键决策记录：agent 用进程内 SSH（x/crypto/ssh）取代 ssh.exe，host key 由门户下发 | 想了解客户端依赖/迁移 |
| [API.md](API.md) | 门户 ↔ agent 的 HTTP 契约（已实现 + 计划中） | 改接口、写 agent 时 |
| [OPS-LOG.md](OPS-LOG.md) | A 服务器上的运维变更记录（cloudflared 改 host 网络、密钥轮换、权限收口） | 疑问"服务器上到底改过什么" |
| [TODO.md](TODO.md) | **未完成事项台账**：上线步骤、安全收口、待验证假设、技术债、v1.0 验收清单 | 每次开工先看；干完就在里面勾掉 |

真实基础设施清单（IP / 域名 / tunnel ID / 站点）不进仓库：
复制 `deploy/inventory.example.yml` 为 `deploy/inventory.yml`（已 gitignore）后填真实值。

客户端仓库 `intranet-agent` 的约束（Go 1.20 钉子、native/external SSH、零入站）见它自己的 `README.md`。

## 历史

`simple-ssh-tunnel-manager/docs/REWRITE-PLAN.md` 是早期"用 WPF 重写桌面 GUI"的方案，已作废
（GUI 被门户取代），保留作为决策过程记录。
