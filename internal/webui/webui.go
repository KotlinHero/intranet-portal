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

	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/probe"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

//go:embed static
var staticFS embed.FS

// Handler 返回门户自身的 mux（挂在 portalHost 上）。
// registerAdmin 由调用方注入管理接口路由（M1 的站点 CRUD），可为 nil。
func Handler(cfg *config.Config, store *sites.Store, checker *probe.Checker, registerAdmin func(*http.ServeMux)) http.Handler {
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
		}
		list := store.List()
		out := make([]item, 0, len(list))
		for _, s := range list {
			base := cfg.PublicScheme + "://" + s.Slug + "." + cfg.BaseDomain
			entry := base
			if s.EntryPath != "" {
				entry = base + s.EntryPath
			}
			st := probe.Status{}
			if s.Enabled {
				st = checker.Get(s.LocalPort)
			}
			out = append(out, item{
				Slug: s.Slug, Name: s.Name, URL: base, EntryURL: entry,
				AgentID: s.AgentID, Enabled: s.Enabled, Status: st,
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
