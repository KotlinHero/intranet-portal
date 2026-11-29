// Package admin 是站点的管理接口（M1）。
//
// 安全模型（三层）：
//  1. 门户密码会话（PORTAL_PASSWORD）挡住整个门户和所有站点子域；
//  2. 这里的 X-Admin-Token（能改什么）。未配置 ADMIN_TOKEN 时管理接口直接禁用；
//  3. agent API 豁免会话，但有自己的 AGENT_TOKEN（fail-closed）。
package admin

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/KotlinHero/intranet-portal/internal/audit"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

// HeaderToken 是管理接口的令牌头。
const HeaderToken = "X-Admin-Token"

// Controller 持有管理接口依赖。
type Controller struct {
	store    *sites.Store
	audit    *audit.Log
	token    string
	onChange func()
	log      *slog.Logger
}

// New 构造 Controller。token 为空表示禁用管理接口。
func New(store *sites.Store, al *audit.Log, token string, onChange func(), log *slog.Logger) *Controller {
	return &Controller{store: store, audit: al, token: token, onChange: onChange, log: log}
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

// guard 校验令牌。
func (c *Controller) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c.token == "" {
			writeErr(w, http.StatusServiceUnavailable, "管理接口未启用：portal 没有配置 ADMIN_TOKEN")
			return
		}
		got := r.Header.Get(HeaderToken)
		if subtle.ConstantTimeCompare([]byte(got), []byte(c.token)) != 1 {
			writeErr(w, http.StatusUnauthorized, "令牌无效")
			return
		}
		next.ServeHTTP(w, r)
	})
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
				LocalPort: port, AgentID: req.AgentID, Enabled: enabled,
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
