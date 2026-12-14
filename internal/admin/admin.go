// Package admin 是站点的管理接口（M1）。
//
// 安全模型（三层）：
//  1. 门户密码会话（PORTAL_PASSWORD）挡住整个门户和所有站点子域；
//  2. 管理接口的凭据有两种，满足其一即可（都不可用则整组禁用，fail-closed）：
//     - 已登录会话（网页用这个，不用再手输令牌）；
//     - X-Admin-Token（脚本/curl 用这个，浏览器里不再需要）。
//  3. agent API 豁免会话，但有自己的 AGENT_TOKEN（fail-closed）。
//
// 会话方式的额外约束：Cookie 作用域是 .<base-domain>，任何一个站点子域被攻破都能
// 发起"同站"请求，所以会话认证下**跨源的状态变更一律拒绝**（见 sameOrigin）。
package admin

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/KotlinHero/intranet-portal/internal/audit"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

// HeaderToken 是管理接口的令牌头。
const HeaderToken = "X-Admin-Token"

// Config 是管理接口的凭据配置。两种凭据满足其一即可。
type Config struct {
	Token      string                   // X-Admin-Token（脚本用）；空表示不启用令牌方式
	Session    func(*http.Request) bool // 已登录会话（网页用）；nil 表示不启用会话方式
	PortalHost string                   // 门户域名，用于跨源校验
}

// Controller 持有管理接口依赖。
type Controller struct {
	store    *sites.Store
	audit    *audit.Log
	cfg      Config
	onChange func()
	log      *slog.Logger
}

// New 构造 Controller。Token 与 Session 都为空时整组接口返回 503（fail-closed）。
func New(store *sites.Store, al *audit.Log, cfg Config, onChange func(), log *slog.Logger) *Controller {
	return &Controller{store: store, audit: al, cfg: cfg, onChange: onChange, log: log}
}

// Register 把路由挂到 mux 上。
func (c *Controller) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/admin/session", c.guard(http.HandlerFunc(c.handleSession)))
	mux.Handle("GET /api/admin/sites", c.guard(http.HandlerFunc(c.handleList)))
	mux.Handle("POST /api/admin/sites", c.guard(http.HandlerFunc(c.handleCreate)))
	mux.Handle("PATCH /api/admin/sites/{slug}", c.guard(http.HandlerFunc(c.handleUpdate)))
	mux.Handle("DELETE /api/admin/sites/{slug}", c.guard(http.HandlerFunc(c.handleDelete)))
	mux.Handle("GET /api/admin/audit", c.guard(http.HandlerFunc(c.handleAudit)))
}

// guard 校验凭据：会话（网页）或 X-Admin-Token（脚本），满足其一即可。
func (c *Controller) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c.cfg.Token == "" && c.cfg.Session == nil {
			writeErr(w, http.StatusServiceUnavailable,
				"管理接口未启用：既没有配置 ADMIN_TOKEN，也没有启用门户密码登录")
			return
		}

		if c.cfg.Session != nil && c.cfg.Session(r) {
			// 会话来自 Cookie（作用域 .<base-domain>）：跨源的状态变更必须拒绝，
			// 否则任何一个站点子域（或它上面的 XSS）都能替你改站点清单。
			if !sameOrigin(r, c.cfg.PortalHost) {
				writeErr(w, http.StatusForbidden, "跨源请求被拒绝")
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		if c.cfg.Token != "" {
			got := r.Header.Get(HeaderToken)
			if subtle.ConstantTimeCompare([]byte(got), []byte(c.cfg.Token)) == 1 {
				next.ServeHTTP(w, r)
				return
			}
		}
		writeErr(w, http.StatusUnauthorized, "需要登录门户，或提供有效的 X-Admin-Token")
	})
}

// sameOrigin 判断请求是否来自门户自己。
//   - GET/HEAD/OPTIONS 不检查（读接口没有副作用）；
//   - Sec-Fetch-Site 存在时必须 same-origin/none（现代浏览器都会发）；
//   - Origin 存在时其 Host 必须是门户域名。
//
// 用令牌的脚本两个头都不发，因此不受影响。
func sameOrigin(r *http.Request, portalHost string) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, portalHost) {
			return false
		}
	}
	return true
}

// handleList 返回完整记录（含 target / localPort），仅供管理界面编辑用。
// 公开的 /api/sites 故意不返回 target —— 少泄露内网拓扑。
func (c *Controller) handleList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"revision": c.store.Revision(),
		"sites":    c.store.List(),
	})
}

func (c *Controller) handleSession(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"revision": c.store.Revision(),
		"actor":    actorOf(r),
	})
}

type createReq struct {
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Target    string `json:"target"`
	EntryPath string `json:"entryPath"`
	CSP       string `json:"csp"` // 站点级 CSP；空=不下发
	AgentID   string `json:"agentId"`
	Enabled   *bool  `json:"enabled"`
	LocalPort int    `json:"localPort"` // 0 = 自动分配
}

func (c *Controller) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}

	req.Slug = strings.ToLower(strings.TrimSpace(req.Slug))
	req.Name = strings.TrimSpace(req.Name)
	req.Target = strings.TrimSpace(req.Target)
	req.EntryPath = strings.TrimSpace(req.EntryPath)
	req.CSP = strings.TrimSpace(req.CSP)
	req.AgentID = strings.TrimSpace(req.AgentID)

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	rev, err := c.store.Mutate(func(current []sites.Site) ([]sites.Site, error) {
		for _, s := range current {
			if s.Slug == req.Slug {
				return nil, fmt.Errorf("slug %q 已存在", req.Slug)
			}
		}
		port := req.LocalPort
		if port == 0 {
			var ok bool
			port, ok = nextFreePort(current)
			if !ok {
				return nil, errors.New("没有可用端口，请清理不再使用的站点")
			}
		}
		next := append(current,
			sites.Site{
				Slug: req.Slug, Name: req.Name, Target: req.Target, EntryPath: req.EntryPath,
				CSP: req.CSP, LocalPort: port, AgentID: req.AgentID, Enabled: enabled,
			},
		)
		return next, nil
	})
	if err != nil {
		writeErr(w, statusFor(err), err.Error())
		return
	}

	site, _ := c.store.BySlug(req.Slug)
	c.record(r, "site.create", req.Slug, map[string]string{
		"target": site.Target, "port": strconv.Itoa(site.LocalPort), "enabled": strconv.FormatBool(site.Enabled),
	})
	c.changed()
	writeJSON(w, http.StatusCreated, map[string]any{"revision": rev, "site": site})
}

type patchReq struct {
	Name      *string `json:"name"`
	Target    *string `json:"target"`
	EntryPath *string `json:"entryPath"`
	CSP       *string `json:"csp"`
	AgentID   *string `json:"agentId"`
	Enabled   *bool   `json:"enabled"`
}

func (c *Controller) handleUpdate(w http.ResponseWriter, r *http.Request) {
	slug := strings.ToLower(r.PathValue("slug"))

	var req patchReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}

	var before sites.Site
	rev, err := c.store.Mutate(func(current []sites.Site) ([]sites.Site, error) {
		for i := range current {
			if current[i].Slug != slug {
				continue
			}
			before = current[i]
			if req.Name != nil {
				current[i].Name = strings.TrimSpace(*req.Name)
			}
			if req.Target != nil {
				current[i].Target = strings.TrimSpace(*req.Target)
			}
			if req.EntryPath != nil {
				current[i].EntryPath = strings.TrimSpace(*req.EntryPath)
			}
			if req.CSP != nil {
				current[i].CSP = strings.TrimSpace(*req.CSP)
			}
			if req.AgentID != nil {
				current[i].AgentID = strings.TrimSpace(*req.AgentID)
			}
			if req.Enabled != nil {
				current[i].Enabled = *req.Enabled
			}
			return current, nil
		}
		return nil, fmt.Errorf("没有 slug 为 %q 的站点", slug)
	})
	if err != nil {
		writeErr(w, statusFor(err), err.Error())
		return
	}

	site, _ := c.store.BySlug(slug)
	detail := map[string]string{}
	if before.Target != site.Target {
		detail["target"] = before.Target + " -> " + site.Target
	}
	if before.Enabled != site.Enabled {
		detail["enabled"] = strconv.FormatBool(before.Enabled) + " -> " + strconv.FormatBool(site.Enabled)
	}
	if before.EntryPath != site.EntryPath {
		detail["entryPath"] = before.EntryPath + " -> " + site.EntryPath
	}
	c.record(r, "site.update", slug, detail)
	c.changed()
	writeJSON(w, http.StatusOK, map[string]any{"revision": rev, "site": site})
}

func (c *Controller) handleDelete(w http.ResponseWriter, r *http.Request) {
	slug := strings.ToLower(r.PathValue("slug"))

	rev, err := c.store.Mutate(func(current []sites.Site) ([]sites.Site, error) {
		next := make([]sites.Site, 0, len(current))
		found := false
		for _, s := range current {
			if s.Slug == slug {
				found = true
				continue
			}
			next = append(next, s)
		}
		if !found {
			return nil, fmt.Errorf("没有 slug 为 %q 的站点", slug)
		}
		return next, nil
	})
	if err != nil {
		writeErr(w, statusFor(err), err.Error())
		return
	}

	c.record(r, "site.delete", slug, nil)
	c.changed()
	writeJSON(w, http.StatusOK, map[string]any{"revision": rev})
}

func (c *Controller) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	if c.audit == nil {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []audit.Entry{}})
		return
	}
	entries, err := c.audit.Tail(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (c *Controller) changed() {
	if c.onChange != nil {
		c.onChange()
	}
}

func (c *Controller) record(r *http.Request, action, slug string, detail map[string]string) {
	if c.audit == nil {
		return
	}
	ip := r.RemoteAddr
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		ip = h
	}
	if err := c.audit.Record(audit.Entry{
		Actor: actorOf(r), Action: action, Slug: slug, Detail: detail, IP: ip,
	}); err != nil && c.log != nil {
		c.log.Warn("写审计失败", "err", err, "action", action, "slug", slug)
	}
}

// actorOf 取 Cloudflare Access 已认证的邮箱；本地调试时退回为 remote。
func actorOf(r *http.Request) string {
	for _, h := range []string{
		"Cf-Access-Authenticated-User-Email",
		"X-Authenticated-User",
	} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return v
		}
	}
	return "unknown"
}

// nextFreePort 从端口区间里挑第一个没被占用的。
func nextFreePort(list []sites.Site) (int, bool) {
	used := make(map[int]bool, len(list))
	for _, s := range list {
		used[s.LocalPort] = true
	}
	for p := sites.MinPort; p <= sites.MaxPort; p++ {
		if !used[p] {
			return p, true
		}
	}
	return 0, false
}

func statusFor(err error) int {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "已存在"):
		return http.StatusConflict
	case strings.Contains(msg, "没有 slug"):
		return http.StatusNotFound
	case strings.Contains(msg, "没有可用端口"):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
