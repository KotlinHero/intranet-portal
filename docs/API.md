# API

门户对外的 HTTP 接口。**契约以本文档为准**，agent 侧按此实现。

- 门户自身域名：`intranet.example.com`
- 认证（M2 起）：Cloudflare Access Service Token
  （请求头 `CF-Access-Client-Id` / `CF-Access-Client-Secret`），由 CF 边缘校验。
- 所有响应都是 `application/json; charset=utf-8`。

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

## 计划中

### `GET /api/agent/desired`（M2）

agent 轮询/长轮询的期望状态。

```json
{
  "revision": 12,
  "uplink": { "host": "203.0.113.10", "port": 22, "user": "tunnel" },
  "sites": [
    { "slug": "demo", "name": "某内网业务系统",
      "localPort": 20011, "target": "192.168.1.10:8080", "entryPath": "/demo/index.html" }
  ],
  "agent": { "targetVersion": "latest", "minSupported": "0.2.0",
             "downloadPath": "/api/agent/v1/binary?arch=amd64", "sha256": "…" }
}
```

支持长轮询：若 `revision` 未变，服务端最多挂起 25 秒再返回（带 `If-None-Match`/`revision` 参数）。

### `POST /api/agent/status`（M2）

```json
{ "agentId": "site-a", "agentVersion": "0.2.0", "sshOk": true,
  "sites": [ { "slug": "demo", "state": "running", "since": "…", "lastError": null } ] }
```

### `POST /api/agent/register`（M2）

安装时登记 agent 和公钥。命中重复 `agentId` 但指纹不同 → `409 id_conflict`（克隆镜像场景）。

```json
{ "agentId": "3f9c21ab", "label": "W7-CHIS-01", "fingerprint": "sha256:…",
  "publicKey": "ssh-ed25519 AAAA… intranet-agent@3f9c21ab" }
```

### `GET /api/agent/v1/binary?arch=amd64`（M2）

返回 agent 二进制，响应头 `X-Checksum-SHA256`；支持 `Range` 续传。接口版本代号固定为 `v1`，
即使将来协议演进也要长期可用 —— 老 agent 靠它完成自我更新。

### 站点管理（M1，网页使用）

| 方法 | 路径 | 说明 |
|---|---|---|
| `POST` | `/api/admin/sites` | 新增站点（校验 slug/端口/target，分配 `localPort`） |
| `PATCH` | `/api/admin/sites/{slug}` | 改名/改 target/启停 |
| `DELETE` | `/api/admin/sites/{slug}` | 删除（停用优先） |

写操作会 bump `revision`，agent 在下一次长轮询时收到。
