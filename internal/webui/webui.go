// Package webui 提供门户自身的页面与 API。
//
// M0 是内嵌的静态页（vanilla JS），M1 起换成 Vite 构建的 React 产物：
// 只需把 vite.config 的 outDir 指向 internal/webui/static 即可，本包不用改。
package webui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/agentdist"
	"github.com/KotlinHero/intranet-portal/internal/agents"
	"github.com/KotlinHero/intranet-portal/internal/agentupdate"
	"github.com/KotlinHero/intranet-portal/internal/audit"
	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/probe"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

//go:embed static
var staticFS embed.FS

// Options 是门户页面额外需要的依赖（nil 表示对应功能不可用）。
type Options struct {
	Dist       *agentdist.Store   // agent 二进制目录（/agent 下载页用）
	Agents     *agents.Registry   // 站点机登记表（状态显示用）
	AgentToken string             // 安装时用到的 AGENT_TOKEN，仅在登录后的下载页展示
	Updates    *agentupdate.Store // 网页手动更新请求（nil 则按钮不可用）
	Audit      *audit.Log         // 手动更新要留审计
}

// Handler 返回门户自身的 mux（挂在 portalHost 上）。
// registerAdmin 由调用方注入管理接口路由（M1 的站点 CRUD），可为 nil。
func Handler(cfg *config.Config, store *sites.Store, checker *probe.Checker, opts Options, registerAdmin func(*http.ServeMux)) http.Handler {
	mux := http.NewServeMux()

	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	// Vite 产物：index.html + /assets/*（构建输出到 internal/webui/static）
	fileServer := http.FileServer(http.FS(sub))
	mux.Handle("GET /assets/", fileServer)
	mux.Handle("GET /static/", http.StripPrefix("/static/", fileServer))
	mux.Handle("GET /favicon.svg", fileServer)
	mux.Handle("GET /favicon.ico", fileServer)

	if registerAdmin != nil {
		registerAdmin(mux)
	}

	// 部署 agent：页面 + 下载 + 站点机状态。全部在登录会话之后（代理层没给它们开豁免）。
	registerAgentDownload(mux, cfg, downloadOptions{
		dist:       opts.Dist,
		agents:     opts.Agents,
		agentToken: opts.AgentToken,
		updates:    opts.Updates,
		audit:      opts.Audit,
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "ok",
			"version": cfg.Version,
			"sites":   len(store.List()),
			"enabled": len(store.Enabled()),
		})
	})

	mux.HandleFunc("GET /api/sites", func(w http.ResponseWriter, r *http.Request) {
		type item struct {
			Slug     string       `json:"slug"`
			Name     string       `json:"name"`
			URL      string       `json:"url"`
			EntryURL string       `json:"entryUrl"`
			AgentID  string       `json:"agentId,omitempty"`
			Enabled  bool         `json:"enabled"`
			Status   probe.Status `json:"status"`
			// agent 自己上报的隧道状态：探活只会说"端口未监听"，
			// 而真正的原因（SSH 认证失败、内网不可达）在 agent 那边。
			AgentState string `json:"agentState,omitempty"`
			AgentError string `json:"agentError,omitempty"`
		}

		// slug → agent 上报的状态（同一 slug 多台 agent 时以最后遍历到的为准）
		reported := map[string]agents.SiteStatus{}
		if opts.Agents != nil {
			for _, st := range opts.Agents.AllStatus() {
				for _, rs := range st.Sites {
					reported[rs.Slug] = rs
				}
			}
		}

		list := store.List()
		out := make([]item, 0, len(list))
		for _, s := range list {
			base := cfg.PublicURL(r.Host, s.Slug+"."+cfg.BaseDomain)
			entry := base
			if s.EntryPath != "" {
				entry = base + s.EntryPath
			}
			st := probe.Status{}
			if s.Enabled {
				st = checker.Get(s.LocalPort)
			}
			rs := reported[s.Slug]
			out = append(out, item{
				Slug: s.Slug, Name: s.Name, URL: base, EntryURL: entry,
				AgentID: s.AgentID, Enabled: s.Enabled, Status: st,
				AgentState: rs.State, AgentError: rs.LastError,
			})
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"portal": map[string]string{
				"host":    cfg.PortalHost,
				"version": cfg.Version,
				"base":    cfg.BaseDomain,
			},
			"generatedAt": time.Now().Format(time.RFC3339),
			"sites":       out,
		})
	})

	// 其余路径一律回落 index.html（SPA 前端路由）。
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		b, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.Error(w, "index.html 缺失", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	})

	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
