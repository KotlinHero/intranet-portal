// 门户上的"部署 agent"页面与下载接口。
//
// 为什么不做成前端路由：下载是浏览器直接导航（点一下就走），而代理层对
// /api/* 的未登录请求返回 401 JSON，对普通路径才会 302 到登录页。所以这里
// 用非 /api 前缀 + 服务端渲染，收藏 /agent 后点开 → 登录 → 直接下载。
package webui

import (
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/agentdist"
	"github.com/KotlinHero/intranet-portal/internal/agents"
	"github.com/KotlinHero/intranet-portal/internal/config"
)

// agentOnlineWindow：agent 每 15s 一次心跳，超过 60s 没动静就算离线。
const agentOnlineWindow = 60 * time.Second

type downloadOptions struct {
	dist       *agentdist.Store
	agents     *agents.Registry
	agentToken string
}

func registerAgentDownload(mux *http.ServeMux, cfg *config.Config, o downloadOptions) {
	portalURL := cfg.PublicURL(cfg.PortalHost, cfg.PortalHost)

	mux.HandleFunc("GET /agent", func(w http.ResponseWriter, r *http.Request) {
		renderAgentPage(w, cfg, portalURL, o)
	})

	mux.HandleFunc("GET /agent/download", func(w http.ResponseWriter, r *http.Request) {
		if o.dist == nil {
			http.Error(w, "未配置 agent 二进制目录", http.StatusNotFound)
			return
		}
		arch := normalizeArch(r.URL.Query().Get("arch"))
		art, ok := o.dist.Latest(arch)
		if !ok {
			http.Error(w, "没有该架构的 agent 二进制（"+arch+"）", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Checksum-SHA256", art.SHA256)
		w.Header().Set("X-Agent-Version", art.Version)
		w.Header().Set("Content-Disposition",
			fmt.Sprintf("attachment; filename=%q", agentdist.Filename(art.Version, art.Arch)))
		http.ServeFile(w, r, art.Path)
	})

	if o.agents != nil {
		mux.HandleFunc("GET /api/agents", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, map[string]any{
				"generatedAt": time.Now().Format(time.RFC3339),
				"agents":      agentViews(o.agents, time.Now()),
			})
		})
	}
}

// normalizeArch 与 agentapi 保持同一套取值，缺省 amd64。
func normalizeArch(arch string) string {
	switch strings.TrimSpace(arch) {
	case "386", "amd64", "arm64":
		return strings.TrimSpace(arch)
	default:
		return "amd64"
	}
}

type agentArtifactView struct {
	Arch    string
	Version string
	Size    string
	SHA256  string
	Short   string
	URL     string
	Primary bool
}

func artifactViews(dist *agentdist.Store) []agentArtifactView {
	if dist == nil {
		return nil
	}
	all := dist.All()
	out := make([]agentArtifactView, 0, len(all))
	for _, a := range all {
		out = append(out, agentArtifactView{
			Arch:    a.Arch,
			Version: a.Version,
			Size:    humanSize(a.Size),
			SHA256:  a.SHA256,
			Short:   shortSum(a.SHA256),
			URL:     "/agent/download?arch=" + a.Arch,
		})
	}
	// 32 位排前面：Win7 老机器大多是 32 位，而 386 版在 64 位系统上也能跑。
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Arch == "386" {
			return true
		}
		if out[j].Arch == "386" {
			return false
		}
		return out[i].Arch < out[j].Arch
	})
	return out
}

type agentOnlineView struct {
	AgentID  string
	Label    string
	Version  string
	Online   bool
	SSHOK    bool
	LastSeen string
	Sites    int
}

func agentViews(reg *agents.Registry, now time.Time) []map[string]any {
	out := make([]map[string]any, 0)
	seen := map[string]bool{}

	for _, a := range reg.List() {
		seen[a.ID] = true
		item := map[string]any{
			"agentId": a.ID,
			"label":   a.Label,
			"version": "",
			"online":  false,
			"sshOk":   false,
			"sites":   []any{},
		}
		if st, ok := reg.StatusOf(a.ID); ok {
			online := now.Sub(st.LastSeen) < agentOnlineWindow
			item["version"] = st.Version
			item["online"] = online
			item["sshOk"] = st.SSHOK
			item["lastSeen"] = st.LastSeen.Format(time.RFC3339)
			item["remote"] = st.Remote
			if len(st.Sites) > 0 {
				item["sites"] = st.Sites
			}
		}
		out = append(out, item)
	}
	// 心跳里有但登记表里没有的（理论上不该出现）也列出来，避免状态黑洞。
	for id, st := range reg.AllStatus() {
		if seen[id] {
			continue
		}
		out = append(out, map[string]any{
			"agentId":  id,
			"version":  st.Version,
			"online":   now.Sub(st.LastSeen) < agentOnlineWindow,
			"sshOk":    st.SSHOK,
			"lastSeen": st.LastSeen.Format(time.RFC3339),
			"remote":   st.Remote,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return fmt.Sprint(out[i]["agentId"]) < fmt.Sprint(out[j]["agentId"])
	})
	return out
}

func onlineViews(reg *agents.Registry, now time.Time) []agentOnlineView {
	if reg == nil {
		return nil
	}
	raw := agentViews(reg, now)
	out := make([]agentOnlineView, 0, len(raw))
	for _, m := range raw {
		v := agentOnlineView{
			AgentID: fmt.Sprint(m["agentId"]),
			Label:   fmt.Sprint(m["label"]),
			Version: fmt.Sprint(m["version"]),
			Online:  m["online"] == true,
			SSHOK:   m["sshOk"] == true,
		}
		if t, ok := m["lastSeen"].(string); ok && t != "" {
			if parsed, err := time.Parse(time.RFC3339, t); err == nil {
				v.LastSeen = humanAgo(now.Sub(parsed))
			}
		}
		if s, ok := m["sites"].([]agents.SiteStatus); ok {
			v.Sites = len(s)
		}
		out = append(out, v)
	}
	return out
}

func humanSize(n int64) string {
	const mb = 1 << 20
	if n >= mb {
		return fmt.Sprintf("%.1f MB", float64(n)/mb)
	}
	return fmt.Sprintf("%d KB", n/1024)
}

func shortSum(sum string) string {
	if len(sum) <= 16 {
		return sum
	}
	return sum[:16] + "…"
}

func humanAgo(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒前", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}

var agentPageTmpl = template.Must(template.New("agent").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>部署 agent · 内网门户</title>
<style>
:root{color-scheme:dark}
body{margin:0;min-height:100vh;background:#0b1220;color:#e5e7eb;
  font-family:system-ui,-apple-system,"Segoe UI","Microsoft YaHei",sans-serif}
.wrap{width:min(94vw,52rem);margin:0 auto;padding:2rem 0 4rem}
a{color:#93c5fd}
h1{font-size:1.15rem;margin:0 0 .3rem}
p.sub{margin:0 0 1.4rem;color:#94a3b8;font-size:.85rem}
.card{background:#111a2e;border:1px solid #1f2b45;border-radius:14px;padding:1.2rem 1.3rem;margin-bottom:1rem}
h2{font-size:.95rem;margin:0 0 .7rem;font-weight:600}
table{width:100%;border-collapse:collapse;font-size:.85rem}
th,td{text-align:left;padding:.45rem .5rem;border-bottom:1px solid #1c2740;vertical-align:middle}
th{color:#94a3b8;font-weight:500;font-size:.78rem}
code{font-family:ui-monospace,Consolas,monospace;font-size:.8rem;color:#c7d2fe;word-break:break-all}
.dl{display:inline-block;padding:.4rem .85rem;border-radius:8px;background:#2563eb;color:#fff;text-decoration:none;font-size:.85rem}
.dl:hover{background:#1d4ed8}
.warn{margin:.8rem 0 0;padding:.55rem .7rem;border-radius:8px;background:#3f2d12;color:#fcd34d;font-size:.8rem}
.note{color:#94a3b8;font-size:.8rem;margin:.6rem 0 0}
.on{color:#86efac}.off{color:#fca5a5}
details{margin-top:.9rem;font-size:.82rem;color:#94a3b8}
summary{cursor:pointer}
pre{margin:.5rem 0 0;padding:.7rem .8rem;background:#0b1220;border:1px solid #1f2b45;border-radius:8px;
  overflow-x:auto;font-size:.78rem;color:#c7d2fe}
.back{display:inline-block;margin-bottom:1rem;font-size:.82rem;text-decoration:none}
</style></head>
<body><div class="wrap">
<a class="back" href="/">← 返回门户</a>
<h1>部署 agent</h1>
<p class="sub">{{.Host}} · 门户版本 {{.PortalVersion}}</p>

<div class="card">
  <h2>下载安装包（单个 exe，双击即可）</h2>
{{if .Artifacts}}
  <table>
    <tr><th>架构</th><th>版本</th><th>大小</th><th>SHA256</th><th></th></tr>
  {{range .Artifacts}}
    <tr>
      <td>{{.Arch}}{{if eq .Arch "386"}}（32 位）{{end}}</td>
      <td>{{.Version}}</td>
      <td>{{.Size}}</td>
      <td><code title="{{.SHA256}}">{{.Short}}</code></td>
      <td><a class="dl" href="{{.URL}}">下载</a></td>
    </tr>
  {{end}}
  </table>
  <p class="warn">拿不准就选 <b>386（32 位）</b> —— 它在 64 位 Windows 上同样能跑；
  64 位版在 32 位系统上只会弹“不是有效的 Win32 应用程序”。</p>
  <p class="note">下载后双击 → 弹出终端窗口 → 依次提示门户地址、AGENT_TOKEN、数据目录 →
  自动复制到 <code>C:\ProgramData\intranet-agent</code> 并注册服务（会请求管理员权限）。</p>
{{else}}
  <p class="note">还没有发布 agent 二进制。在 A 上执行
  <code>deploy/publish-agent.sh &lt;版本号&gt;</code>（32 位再加 <code>ARCH=386</code>）后刷新本页。</p>
{{end}}
</div>

{{if .Token}}
<div class="card">
  <h2>安装时需要的 AGENT_TOKEN</h2>
  <p class="note">安装程序会问一次，粘贴即可。装完之后用不到它（服务自己会用）。</p>
  <details>
    <summary>显示安装令牌</summary>
    <pre>{{.Token}}</pre>
  </details>
  <p class="note">也可以完全跳过交互，用命令行装：</p>
  <pre>intranet-agent.exe setup --portal {{.PortalURL}} --agent-token &lt;上面的值&gt;</pre>
</div>
{{end}}

<div class="card">
  <h2>已登记的站点机</h2>
{{if .Agents}}
  <table>
    <tr><th>agentId</th><th>主机</th><th>版本</th><th>状态</th><th>隧道</th></tr>
  {{range .Agents}}
    <tr>
      <td><code>{{.AgentID}}</code></td>
      <td>{{.Label}}</td>
      <td>{{.Version}}</td>
      <td>{{if .Online}}<span class="on">在线 · {{.LastSeen}}</span>{{else}}<span class="off">离线{{if .LastSeen}} · {{.LastSeen}}{{end}}</span>{{end}}</td>
      <td>{{.Sites}}</td>
    </tr>
  {{end}}
  </table>
  <p class="note">新增站点时<b>不需要</b>手填 agentId：站点会自动下发给当前在线的那台 agent。</p>
{{else}}
  <p class="note">还没有 agent 连上来。装好并启动服务后，这里会在一分钟内出现一行记录。</p>
{{end}}
</div>

<p class="note">装好之后回到 <a href="/">门户首页</a> 新增站点即可（内网地址 + 入口路径），
保存后 3 秒内隧道就会起来。</p>
</div></body></html>`))

type agentPageData struct {
	Host          string
	PortalVersion string
	PortalURL     string
	Artifacts     []agentArtifactView
	Token         string
	Agents        []agentOnlineView
}

func renderAgentPage(w http.ResponseWriter, cfg *config.Config, portalURL string, o downloadOptions) {
	data := agentPageData{
		Host:          cfg.PortalHost,
		PortalVersion: cfg.Version,
		PortalURL:     portalURL,
		Artifacts:     artifactViews(o.dist),
		Token:         o.agentToken,
		Agents:        onlineViews(o.agents, time.Now()),
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := agentPageTmpl.Execute(w, data); err != nil {
		http.Error(w, "渲染失败", http.StatusInternalServerError)
	}
}
