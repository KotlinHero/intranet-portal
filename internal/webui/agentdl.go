// 门户上的"部署 agent"页面与下载接口。
//
// 为什么不做成前端路由：下载是浏览器直接导航（点一下就走），而代理层对
// /api/* 的未登录请求返回 401 JSON，对普通路径才会 302 到登录页。所以这里
// 用非 /api 前缀 + 服务端渲染，收藏 /agent 后点开 → 登录 → 直接下载。
package webui

import (
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/agentdist"
	"github.com/KotlinHero/intranet-portal/internal/agents"
	"github.com/KotlinHero/intranet-portal/internal/agentupdate"
	"github.com/KotlinHero/intranet-portal/internal/audit"
	"github.com/KotlinHero/intranet-portal/internal/config"
)

// agentOnlineWindow：agent 每 15s 一次心跳，超过 60s 没动静就算离线。
const agentOnlineWindow = 60 * time.Second

type downloadOptions struct {
	dist       *agentdist.Store
	agents     *agents.Registry
	agentToken string
	updates    *agentupdate.Store // nil 表示不支持网页手动更新
	audit      *audit.Log
}

func registerAgentDownload(mux *http.ServeMux, cfg *config.Config, o downloadOptions) {
	portalURL := cfg.PublicURL(cfg.PortalHost, cfg.PortalHost)

	mux.HandleFunc("GET /agent", func(w http.ResponseWriter, r *http.Request) {
		renderAgentPage(w, r, cfg, portalURL, o)
	})

	// 网页上的"立即更新 / 取消"：表单 POST，同源校验 + 审计。
	// /agent 没有登录豁免（见 AGENTS.md 硬规则 #11），所以这里一定是已登录会话；
	// Cookie 是 SameSite=Lax，跨站表单也带不上它，Origin 校验只是第二道锁。
	mux.HandleFunc("POST /agent/update", func(w http.ResponseWriter, r *http.Request) {
		if !sameSite(r, cfg.PortalHost) {
			http.Error(w, "跨源请求被拒绝", http.StatusForbidden)
			return
		}
		if o.updates == nil || o.agents == nil {
			redirectAgent(w, r, "disabled")
			return
		}
		agentID := strings.TrimSpace(r.FormValue("agentId"))
		if agentID == "" {
			redirectAgent(w, r, "bad")
			return
		}
		if _, ok := o.agents.Get(agentID); !ok {
			redirectAgent(w, r, "unknown")
			return
		}

		switch strings.TrimSpace(r.FormValue("action")) {
		case "update":
			if err := o.updates.Put(agentupdate.Request{AgentID: agentID, RequestedBy: actorOf(r)}); err != nil {
				redirectAgent(w, r, "error")
				return
			}
			recordAudit(o, r, "agent.update.request", agentID)
			redirectAgent(w, r, "queued")
		case "cancel":
			if err := o.updates.Delete(agentID); err != nil {
				redirectAgent(w, r, "error")
				return
			}
			recordAudit(o, r, "agent.update.cancel", agentID)
			redirectAgent(w, r, "cancelled")
		default:
			redirectAgent(w, r, "bad")
		}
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
				"agents":      buildAgentViews(o.agents, time.Now(), o.dist, o.updates),
			})
		})
	}
}

// sameSite 只放行门户自己发起的表单提交。
func sameSite(r *http.Request, portalHost string) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Hostname(), portalHost) {
			return false
		}
	}
	return true
}

func redirectAgent(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/agent?m="+url.QueryEscape(msg), http.StatusSeeOther)
}

func recordAudit(o downloadOptions, r *http.Request, action, agentID string) {
	if o.audit == nil {
		return
	}
	ip := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		ip = h
	}
	_ = o.audit.Record(audit.Entry{
		Actor: actorOf(r), Action: action, Slug: agentID, IP: ip,
	})
}

// actorOf 优先取认证代理注入的身份头；门户只有共享密码，本地就是 portal-session。
func actorOf(r *http.Request) string {
	for _, h := range []string{
		"Cf-Access-Authenticated-User-Email",
		"X-Authenticated-User",
	} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return v
		}
	}
	return "portal-session"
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

// agentView 是页面与 /api/agents 共用的视图。
type agentView struct {
	AgentID       string              `json:"agentId"`
	Label         string              `json:"label"`
	Version       string              `json:"version"`
	Arch          string              `json:"arch,omitempty"`
	ArchKnown     bool                `json:"archKnown"`
	LatestVersion string              `json:"latestVersion,omitempty"`
	Outdated      bool                `json:"outdated"`
	Online        bool                `json:"online"`
	SSHOK         bool                `json:"sshOk"`
	LastSeen      string              `json:"lastSeen,omitempty"`
	Remote        string              `json:"remote,omitempty"`
	Sites         []agents.SiteStatus `json:"sites"`
	PendingUpdate bool                `json:"pendingUpdate"`
	PendingAgo    string              `json:"pendingAgo,omitempty"`
	PendingTries  int                 `json:"pendingAttempts,omitempty"`
	CanUpdate     bool                `json:"canUpdate"`
}

// buildAgentViews 把登记表、心跳、二进制版本与手动更新请求合成一份视图。
func buildAgentViews(reg *agents.Registry, now time.Time, dist *agentdist.Store, updates *agentupdate.Store) []agentView {
	if reg == nil {
		return nil
	}
	out := make([]agentView, 0)
	seen := map[string]bool{}

	add := func(id, label string, st agents.Status, hasStatus bool) {
		v := agentView{AgentID: id, Label: label, Sites: []agents.SiteStatus{}}
		if hasStatus {
			v.Version = st.Version
			v.Arch = st.Arch
			v.SSHOK = st.SSHOK
			v.Remote = st.Remote
			if !st.LastSeen.IsZero() {
				v.Online = now.Sub(st.LastSeen) < agentOnlineWindow
				v.LastSeen = st.LastSeen.Format(time.RFC3339)
			}
			if len(st.Sites) > 0 {
				v.Sites = st.Sites
			}
		}
		v.ArchKnown = v.Arch != ""
		if v.ArchKnown && dist != nil {
			if art, ok := dist.Latest(v.Arch); ok {
				v.LatestVersion = art.Version
				v.Outdated = v.Version != "" && agentdist.CompareVersions(art.Version, v.Version) > 0
			}
		}
		if updates != nil {
			if u, ok := updates.Get(id); ok && !u.Expired(now) {
				v.PendingUpdate = true
				v.PendingAgo = humanAgo(now.Sub(u.RequestedAt))
				v.PendingTries = u.Attempts
			}
		}
		v.CanUpdate = v.Outdated && v.ArchKnown && !v.PendingUpdate
		out = append(out, v)
	}

	for _, a := range reg.List() {
		seen[a.ID] = true
		st, ok := reg.StatusOf(a.ID)
		add(a.ID, a.Label, st, ok)
	}
	// 心跳里有但登记表里没有的（理论上不该出现）也列出来，避免状态黑洞。
	for id, st := range reg.AllStatus() {
		if seen[id] {
			continue
		}
		add(id, "", st, true)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AgentID < out[j].AgentID })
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
.wrap{width:min(94vw,58rem);margin:0 auto;padding:2rem 0 4rem}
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
.badge{display:inline-block;margin-left:.35rem;padding:.05rem .4rem;border-radius:999px;
  background:#3f2d12;color:#fcd34d;font-size:.72rem;white-space:nowrap}
.ok{display:inline-block;margin-left:.35rem;color:#86efac;font-size:.72rem}
.btn{display:inline-block;margin:0;padding:.3rem .7rem;border:1px solid #2563eb;border-radius:8px;
  background:#2563eb;color:#fff;font-size:.8rem;cursor:pointer}
.btn:hover{background:#1d4ed8}
.btn.ghost{background:transparent;border-color:#334155;color:#cbd5e1}
.btn.ghost:hover{background:#1e293b}
form.inline{display:inline-block;margin:0 0 0 .3rem}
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
  自动复制到 <code>C:ProgramDataintranet-agent</code> 并注册服务（会请求管理员权限）。</p>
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
{{if .Msg}}<p class="warn">{{.Msg}}</p>{{end}}
{{if .Agents}}
  <table>
    <tr><th>agentId</th><th>主机</th><th>架构</th><th>版本</th><th>状态</th><th>隧道</th><th>操作</th></tr>
  {{range .Agents}}
    <tr>
      <td><code>{{.AgentID}}</code></td>
      <td>{{.Label}}</td>
      <td>{{if .ArchKnown}}{{.Arch}}{{else}}—{{end}}</td>
      <td>{{if .Version}}{{.Version}}{{else}}—{{end}}{{if .Outdated}}<span class="badge">可更新 → {{.LatestVersion}}</span>{{else if .LatestVersion}}<span class="ok">最新</span>{{end}}</td>
      <td>{{if .Online}}<span class="on">在线 · {{.LastSeen}}</span>{{else}}<span class="off">离线{{if .LastSeen}} · {{.LastSeen}}{{end}}</span>{{end}}</td>
      <td>{{len .Sites}}</td>
      <td>
      {{if .PendingUpdate}}
        <span class="badge">已请求 · {{.PendingAgo}}{{if gt .PendingTries 1}} · 第 {{.PendingTries}} 次{{end}}</span>
        <form class="inline" method="post" action="/agent/update">
          <input type="hidden" name="agentId" value="{{.AgentID}}">
          <input type="hidden" name="action" value="cancel">
          <button class="btn ghost" type="submit">取消</button>
        </form>
      {{else if .CanUpdate}}
        <form class="inline" method="post" action="/agent/update">
          <input type="hidden" name="agentId" value="{{.AgentID}}">
          <input type="hidden" name="action" value="update">
          <button class="btn" type="submit">立即更新</button>
        </form>
      {{else if not .ArchKnown}}
        <span class="note">架构未知（等 agent 上报）</span>
      {{else}}
        <span class="note">—</span>
      {{end}}
      </td>
    </tr>
  {{end}}
  </table>
  <p class="note">「立即更新」会跳过 agent 的维护窗口（默认 02:00–05:00）：agent 下次心跳
  （≤25 秒）开始下载，校验 SHA256 后替换自身并退出，由服务管理器用新版本拉起。
  更新期间该机所有隧道会中断几秒。**旧版 agent 不认识 force，仍会等到维护窗口**；
  它自动升级一次之后，这个按钮才是"立即"生效。</p>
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
	Agents        []agentView
	Msg           string
}

var agentMsgs = map[string]string{
	"queued":    "已下发更新请求：agent 下次心跳（≤25 秒）开始下载，完成后版本号会变。",
	"cancelled": "已取消这台 agent 的更新请求。",
	"unknown":   "没有这台 agent（可能已经被删除）。",
	"disabled":  "手动更新未启用：门户没有挂载更新请求表。",
	"bad":       "请求参数不对。",
	"error":     "写入更新请求失败，请稍后重试。",
}

func renderAgentPage(w http.ResponseWriter, r *http.Request, cfg *config.Config, portalURL string, o downloadOptions) {
	data := agentPageData{
		Host:          cfg.PortalHost,
		PortalVersion: cfg.Version,
		PortalURL:     portalURL,
		Artifacts:     artifactViews(o.dist),
		Token:         o.agentToken,
		Agents:        buildAgentViews(o.agents, time.Now(), o.dist, o.updates),
		Msg:           agentMsgs[strings.TrimSpace(r.URL.Query().Get("m"))],
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := agentPageTmpl.Execute(w, data); err != nil {
		http.Error(w, "渲染失败", http.StatusInternalServerError)
	}
}
