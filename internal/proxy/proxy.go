// Package proxy 是按域名分发的反向代理。
//
// 规则（M0）：
//   - Host == portalHost          → 交给门户 UI/API
//   - Host == <slug>.<baseDomain> → 反代到 127.0.0.1:<localPort>（只绑回环，由 ssh -R 提供）
//   - 其他 Host                   → 404
//
// 这里刻意不做成通用代理：只反代清单里存在且已启用的 slug，避免变成开放代理。
package proxy

import (
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/auth"
	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

// Handler 实现 http.Handler。
type Handler struct {
	cfg     *config.Config
	store   *sites.Store
	log     *slog.Logger
	portal  http.Handler     // 门户自身（UI + API + /healthz）
	session *auth.Controller // 密码登录；nil 或未启用则不拦

	mu      sync.Mutex
	proxies map[string]*httputil.ReverseProxy // key: slug|localPort

	// static 是站点静态资源的进程内缓存（见 cache.go）。TTL 为 0 时是 nil，完全不启用。
	static *staticCache

	// brotli 表示客户端接受 br 时优先用 brotli（COMPRESS_BROTLI=0 关闭）。
	brotli bool
}

// New 构造 Handler。
func New(cfg *config.Config, store *sites.Store, log *slog.Logger, portal http.Handler) *Handler {
	return &Handler{
		cfg:     cfg,
		store:   store,
		log:     log,
		portal:  portal,
		proxies: map[string]*httputil.ReverseProxy{},
		static:  newStaticCache(cfg.StaticCacheTTL, cfg.StaticCacheImmutableTTL, 0, 0),
		brotli:  cfg.BrotliEnabled,
	}
}

// SetPortal 设置门户自身的 handler（先构造 handler 再注入 UI，避免循环依赖）。
func (h *Handler) SetPortal(portal http.Handler) {
	h.mu.Lock()
	h.portal = portal
	h.mu.Unlock()
}

// SetSession 注入密码登录控制器（先构造 handler 再注入，避免循环依赖）。
func (h *Handler) SetSession(s *auth.Controller) {
	h.mu.Lock()
	h.session = s
	h.mu.Unlock()
}

func (h *Handler) sessionOf() *auth.Controller {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.session
}

// Invalidate 清空代理缓存（清单变更后调用）。
func (h *Handler) Invalidate() {
	h.mu.Lock()
	h.proxies = map[string]*httputil.ReverseProxy{}
	h.mu.Unlock()
	h.static.clear()
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := normalizeHost(r.Host)

	// 登录/登出只挂在门户域名上；站点子域由下面的 gate 统一跳到门户登录页。
	if sess := h.sessionOf(); sess != nil && sess.Enabled() && host == h.cfg.PortalHost {
		switch r.URL.Path {
		case "/login":
			sess.ServeLogin(w, r)
			return
		case "/logout":
			sess.ServeLogout(w, r)
			return
		}
	}

	// 只对门户域名和合法站点子域拦截；未知/深层子域继续走 404，避免变成开放跳转。
	if sess := h.sessionOf(); sess != nil && sess.Enabled() &&
		(host == h.cfg.PortalHost || h.isSiteHost(host)) &&
		!h.authExempt(r, host) && !sess.Authenticated(r) {
		h.requireLogin(w, r, host)
		return
	}

	switch {
	case host == h.cfg.PortalHost:
		h.mu.Lock()
		portal := h.portal
		h.mu.Unlock()
		if portal == nil {
			http.Error(w, "门户未就绪", http.StatusServiceUnavailable)
			return
		}
		portal.ServeHTTP(w, r)
		return
	case strings.HasSuffix(host, "."+h.cfg.BaseDomain):
		slug := strings.TrimSuffix(host, "."+h.cfg.BaseDomain)
		if slug == "" || strings.Contains(slug, ".") {
			h.notFound(w, r)
			return
		}
		h.serveSite(w, r, host, slug)
		return
	default:
		h.notFound(w, r)
	}
}

// isSiteHost 判断 host 是否是合法的单层站点子域。
func (h *Handler) isSiteHost(host string) bool {
	if !strings.HasSuffix(host, "."+h.cfg.BaseDomain) {
		return false
	}
	slug := strings.TrimSuffix(host, "."+h.cfg.BaseDomain)
	return slug != "" && !strings.Contains(slug, ".")
}

// authExempt 返回不需要会话就能访问的路径。
//   - /healthz：容器自检
//   - /api/agent/*：有自己的 AGENT_TOKEN（fail-closed）
//   - /api/admin/*：自己有凭据（登录会话或 X-Admin-Token，fail-closed）。
//     保留豁免是为了让 curl 带令牌直接调用时不被 302 到登录页。
func (h *Handler) authExempt(r *http.Request, host string) bool {
	if host != h.cfg.PortalHost {
		return false
	}
	if r.URL.Path == "/healthz" {
		return true
	}
	return strings.HasPrefix(r.URL.Path, "/api/agent/") ||
		strings.HasPrefix(r.URL.Path, "/api/admin/")
}

// requireLogin 把浏览器跳到门户登录页；门户自己的 API 返回 401，避免前端拿到 HTML。
func (h *Handler) requireLogin(w http.ResponseWriter, r *http.Request, host string) {
	if host == h.cfg.PortalHost && strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "需要登录"})
		return
	}
	next := r.URL.RequestURI()
	if host != h.cfg.PortalHost {
		next = h.cfg.PublicURL(r.Host, host) + r.URL.RequestURI()
	}
	target := h.cfg.PublicURL(r.Host, h.cfg.PortalHost) + "/login?next=" + url.QueryEscape(next)
	http.Redirect(w, r, target, http.StatusFound)
}

func (h *Handler) serveSite(w http.ResponseWriter, r *http.Request, host, slug string) {
	site, ok := h.store.BySlug(slug)
	if !ok {
		h.notFound(w, r)
		return
	}
	if !site.Enabled {
		h.renderPage(w, r, http.StatusServiceUnavailable, site.Name, "该站点已停用")
		return
	}

	// 根路径直接跳到入口页，省掉一次 302 打到内网应用上（老应用对 "/" 常常 404）。
	// 注意：入口路径解析后仍是根路径时（"/"、"/?x=1"、"/#/login"）不能跳 ——
	// 那等于自己跳自己，浏览器会以 ERR_TOO_MANY_REDIRECTS 收场。
	if r.URL.Path == "/" {
		if target := entryURL(h.cfg.PublicURL(r.Host, host), site.EntryPath); target != "" {
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
	}

	// 热门静态资源直接回，不再过隧道（隧道带宽只有几十 KB/s）。
	uri := r.URL.RequestURI()
	// 内容哈希 URL 用长 TTL：这类资源内容一变 URL 就变，没必要每 30 分钟回隧道重下。
	cacheTTL := h.cacheTTLFor(r)
	// 只有 GET/HEAD 能命中缓存；Range 请求也必须原样转发 —— 缓存里是整份内容，
	// 拿它去回 200 会破坏断点续传。
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("Range") == "" {
		if ent, ok := h.static.get(cacheKey(slug, uri)); ok {
			if h.serveFromCache(w, r, ent) {
				return
			}
		}
	}

	r = h.withCapture(r, cacheTTL)
	cap, _ := r.Context().Value(captureKey{}).(*responseCapture)
	defer func() { h.finishCapture(cap, slug, uri) }()

	// 上游可能把 .js 当 application/octet-stream 发（不压缩），门户侧兜底压缩。
	cw := newCompressWriter(w, r, h.brotli)
	defer cw.Close()
	h.proxyFor(site).ServeHTTP(cw, r)
}

// cacheTTLFor 决定这个请求的缓存时长：内容哈希资源用长 TTL，其余用默认 TTL。
func (h *Handler) cacheTTLFor(r *http.Request) time.Duration {
	if h.static == nil {
		return 0
	}
	if immutableURL(r.URL.Path, r.URL.RawQuery) {
		return h.static.immutableTTL
	}
	return h.static.ttl
}

// proxyFor 按 (slug, localPort) 缓存 ReverseProxy，避免每请求重建。
func (h *Handler) proxyFor(site sites.Site) *httputil.ReverseProxy {
	key := site.Slug + "|" + strconv.Itoa(site.LocalPort)

	h.mu.Lock()
	defer h.mu.Unlock()
	if p, ok := h.proxies[key]; ok {
		return p
	}
	p := h.build(site)
	h.proxies[key] = p
	return p
}

// upstreamTransport 是所有站点共用的上游 Transport（按 host:port 各自池化）。
//
// MaxIdleConnsPerHost 必须调大：Go 默认只有 2。每条到站点机的连接都建立在 SSH 之上，
// 新建一次 = 一次 SSH channel + agent 拨内网 target，实测 0.4–4.8 秒；复用热连接只要
// 50 毫秒。浏览器打开一个页面会并发 6 条，默认值会让其中 4 条每次请求都重连、用完即弃
// —— 这就是"换成门户反代之后明显变慢"的根因（同一台机器、同一条隧道，只是中间多了一跳）。
var upstreamTransport = &http.Transport{
	Proxy:               nil,
	DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	MaxIdleConns:        512,
	MaxIdleConnsPerHost: 64,
	IdleConnTimeout:     120 * time.Second,
	// 压缩交给上游/Cloudflare：代理端不要再解压一遍再原样发出去。
	DisableCompression:    true,
	ExpectContinueTimeout: 1 * time.Second,
}

func (h *Handler) build(site sites.Site) *httputil.ReverseProxy {
	upstream := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(site.LocalPort))}
	publicHost := site.Slug + "." + h.cfg.BaseDomain
	scheme := h.cfg.PublicScheme

	log := h.log.With("site", site.Slug, "port", site.LocalPort)

	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstream)
			// SetURL 会把 Out.Host 改成上游地址，这里必须还原成客户端发的 Host：
			// 老系统（Tomcat / Apache-Coyote）就是这么生成 302 的。
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Forwarded-Proto", scheme)
			pr.Out.Header.Set("X-Forwarded-Host", pr.In.Host)
			for k, v := range site.Headers { // 预留：站点级附加头
				pr.Out.Header.Set(k, v)
			}
		},
		ModifyResponse: func(res *http.Response) error {
			// 端口跟着本次请求走（直连 8443 时 Host 带端口，经 CF 时不带）。
			publicAuthority := h.cfg.PublicAuthority(res.Request.Host, publicHost)
			rewriteLocation(res.Header, upstream.Host, publicHost, publicAuthority, scheme)
			// 站点级 CSP：把页面里硬编码的内网绝对地址在发出前就拦掉。
			// 访问者不在那个网段时，这类请求会一直等到 TCP 超时（实测 20 秒），
			// 同步 <script> 还会阻塞解析，整页白屏。
			applySiteCSP(res, site.CSP)
			h.captureResponse(res)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil { // 客户端主动断开：不要刷日志
				return
			}
			log.Warn("反代失败", "err", err)
			h.renderPage(w, r, http.StatusServiceUnavailable, site.Name,
				"内网站点暂时不可达，正在重试…")
		},
		Transport:     upstreamTransport,
		FlushInterval: -1, // 流式透传（SSE / 大文件导出）
	}
}

// rewriteLocation 把上游吐出来的绝对跳转改写成对外域名 + https。
//
// 典型情况：Tomcat 收到 Host: demo.example.com 后返回
// Location: http://demo.example.com/demo/index.html —— 只需要升级 scheme。
// 另一种：上游用了自己看到的地址（127.0.0.1:20011），要把主机名整体换掉。
func rewriteLocation(hdr http.Header, upstreamHost, publicHost, publicAuthority, scheme string) {
	locs := hdr.Values("Location")
	if len(locs) == 0 {
		return
	}
	out := make([]string, 0, len(locs))
	for _, raw := range locs {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			out = append(out, raw) // 相对跳转，原样保留
			continue
		}
		if u.Host == upstreamHost || equalHost(u.Host, "127.0.0.1") || equalHost(u.Host, "localhost") {
			u.Host = publicAuthority
		}
		if equalHost(u.Host, publicHost) {
			u.Scheme = scheme
			u.Host = publicAuthority // 补上非默认端口
		}
		out = append(out, u.String())
	}
	hdr.Del("Location")
	for _, v := range out {
		hdr.Add("Location", v)
	}
}

func equalHost(a, b string) bool {
	return strings.EqualFold(normalizeHost(a), normalizeHost(b))
}

// entryURL 返回根路径应跳转到的入口地址；返回空表示不跳转，直接反代根路径。
//
// entryPath 是直接拼在对外域名后面的，所以必须挡住"解析后仍然落在根路径"的写法：
// 填 "/"、"/?x=1"、"/#/login" 时拼接结果与当前地址相同，浏览器会无限 302。
func entryURL(publicURL, entryPath string) string {
	entryPath = strings.TrimSpace(entryPath)
	if entryPath == "" {
		return ""
	}
	u, err := url.Parse(entryPath)
	if err != nil {
		return "" // 坏配置当成没配置：宁可直连根路径，也不要 302 自跳
	}
	if u.Path == "" || u.Path == "/" {
		return ""
	}
	return publicURL + entryPath
}

// normalizeHost 去掉端口并转小写。
func normalizeHost(h string) string {
	h = strings.TrimSpace(strings.ToLower(h))
	if h == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return strings.TrimSuffix(h, ".")
}

func (h *Handler) notFound(w http.ResponseWriter, r *http.Request) {
	h.renderPage(w, r, http.StatusNotFound, "", "未知站点")
}

// renderPage 给浏览器一个可读的兜底页面；给 API 客户端返回纯文本。
func (h *Handler) renderPage(w http.ResponseWriter, r *http.Request, code int, title, msg string) {
	if !wantsHTML(r) {
		http.Error(w, msg, code)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if code == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "2")
	}
	w.WriteHeader(code)
	name := html.EscapeString(title)
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="2">
<title>%[2]s</title>
<style>body{font-family:system-ui,sans-serif;background:#0b1220;color:#e5e7eb;display:grid;place-items:center;height:100vh;margin:0}
.box{text-align:center;max-width:32rem;padding:2rem}h1{font-size:1.1rem;font-weight:600;margin:0 0 .5rem}
p{color:#94a3b8;margin:0;font-size:.9rem}</style></head>
<body><div class="box"><h1>%[1]s</h1><p>%[3]s</p></div></body></html>`,
		name, pageTitle(name), html.EscapeString(msg))
}

func pageTitle(name string) string {
	if name == "" {
		return "内网门户"
	}
	return name
}

func wantsHTML(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/html") || r.Header.Get("Sec-Fetch-Mode") != ""
}
