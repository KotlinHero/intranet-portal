// portal 是内网门户：按域名把请求分发到各内网站点的反向代理，并提供导航页。
//
// 这个进程不建立隧道、不碰内网 —— 隧道由 intranet-agent 用 ssh -R 打在 A 的回环上。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/admin"
	"github.com/KotlinHero/intranet-portal/internal/agentapi"
	"github.com/KotlinHero/intranet-portal/internal/agentdist"
	"github.com/KotlinHero/intranet-portal/internal/agents"
	"github.com/KotlinHero/intranet-portal/internal/agentupdate"
	"github.com/KotlinHero/intranet-portal/internal/audit"
	"github.com/KotlinHero/intranet-portal/internal/auth"
	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/probe"
	"github.com/KotlinHero/intranet-portal/internal/proxy"
	"github.com/KotlinHero/intranet-portal/internal/sites"
	"github.com/KotlinHero/intranet-portal/internal/webui"
)

// version 由 -ldflags "-X main.version=..." 注入。
var version = "dev"

func main() {
	cfg, err := config.Load(os.Args[1:], version)
	if err != nil {
		fmt.Fprintf(os.Stderr, "参数错误: %v\n", err)
		os.Exit(2)
	}
	if cfg.ShowVersion {
		fmt.Println(version)
		return
	}

	log := newLogger(cfg.LogLevel)

	if cfg.Healthcheck {
		os.Exit(healthcheck(cfg, log))
	}

	if err := run(cfg, log); err != nil {
		log.Error("退出", "err", err)
		os.Exit(1)
	}
}

func run(cfg *config.Config, log *slog.Logger) error {
	sitesPath := filepath.Join(cfg.DataDir, "sites.json")
	store, err := sites.Open(sitesPath, cfg.PortMin, cfg.PortMax)
	if err != nil {
		return fmt.Errorf("加载站点清单失败: %w", err)
	}

	checker := probe.New(3*time.Second, 800*time.Millisecond)

	al, err := audit.Open(filepath.Join(cfg.DataDir, "audit.log"))
	if err != nil {
		return fmt.Errorf("打开审计日志失败: %w", err)
	}

	handler := proxy.New(cfg, store, log, nil) // 先占位，构造完 UI 再回填

	session := auth.New(auth.Config{
		Password:     cfg.AuthPassword,
		Secret:       cfg.AuthSessionSecret,
		PortalHost:   cfg.PortalHost,
		BaseDomain:   cfg.BaseDomain,
		CookieDomain: cfg.AuthCookieDomain,
		TTL:          cfg.AuthSessionTTL,
		Secure:       cfg.PublicScheme == "https",
	}, log)
	if !session.Enabled() {
		log.Warn("PORTAL_PASSWORD 为空：登录保护未启用（生产环境必须配置）")
	}
	handler.SetSession(session)

	reg, err := agents.Open(filepath.Join(cfg.DataDir, "agents.json"))
	if err != nil {
		return fmt.Errorf("加载 agent 登记表失败: %w", err)
	}
	updates, err := agentupdate.Open(filepath.Join(cfg.DataDir, "agent_updates.json"))
	if err != nil {
		return fmt.Errorf("加载 agent 更新请求表失败: %w", err)
	}
	notifier := agentapi.NewNotifier()

	onChange := func() {
		handler.Invalidate()
		checker.Reset()
		notifier.Bump() // 唤醒长轮询中的 agent：新增站点 1 秒内起隧道
		log.Info("站点清单已变更", "revision", store.Revision(), "sites", len(store.List()))
	}
	// 管理接口凭据：已登录会话（网页）或 X-Admin-Token（脚本）。密码登录没启用时
	// 只留令牌，两种都没有则整组接口 503（fail-closed）。
	var adminSession func(*http.Request) bool
	if session.Enabled() {
		adminSession = session.Authenticated
	}
	adminCtl := admin.New(store, al, admin.Config{
		Token:      cfg.AdminToken,
		Session:    adminSession,
		PortalHost: cfg.PortalHost,
	}, onChange, log)
	dist := agentdist.New(cfg.AgentDistDir)
	agentCtl := agentapi.New(agentapi.Config{
		Token:              cfg.AgentToken,
		Uplink:             agentapi.Uplink{User: cfg.UplinkUser, Host: cfg.UplinkHost, Port: cfg.UplinkPort, HostKeys: cfg.UplinkHostKeys},
		AuthorizedKeysPath: cfg.AuthorizedKeysPath,
		Dist:               dist,
		UpdateMode:         cfg.AgentUpdateMode,
		MinSupported:       cfg.AgentMinSupported,
	}, store, reg, notifier, log)
	agentCtl.SetUpdates(updates)

	ui := webui.Handler(cfg, store, checker, webui.Options{
		Dist:       dist,
		Agents:     reg,
		AgentToken: cfg.AgentToken,
		Updates:    updates,
		Audit:      al,
	}, func(mux *http.ServeMux) {
		adminCtl.Register(mux)
		agentCtl.Register(mux)
	})
	handler.SetPortal(ui)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 清单文件一改就热加载（M0 靠手改 JSON，M1 起网页写同一个文件）。
	go store.Watch(ctx, 2*time.Second, func() {
		handler.Invalidate()
		checker.Reset()
		log.Info("站点清单已重载", "path", sitesPath, "sites", len(store.List()))
	})

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           logRequests(log, handler),
		ReadHeaderTimeout: 15 * time.Second,
		// 不设 WriteTimeout：导出大文件/长轮询会被它切断。
		IdleTimeout: 120 * time.Second,
		ErrorLog:    slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", cfg.Listen, err)
	}

	log.Info("门户已启动",
		"version", version,
		"listen", cfg.Listen,
		"portalHost", cfg.PortalHost,
		"baseDomain", cfg.BaseDomain,
		"sites", len(store.List()),
		"data", sitesPath,
		"portRange", fmt.Sprintf("%d-%d", cfg.PortMin, cfg.PortMax),
		"adminEnabled", cfg.AdminToken != "",
		"agentAPI", cfg.AgentToken != "",
		"uplink", cfg.UplinkUser+"@"+cfg.UplinkHost,
	)

	errc := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		log.Info("收到退出信号，正在关闭…")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// healthcheck 供容器 HEALTHCHECK 使用（distroless 里没有 curl/wget）。
func healthcheck(cfg *config.Config, log *slog.Logger) int {
	host, port := "127.0.0.1", config.ParsePort(cfg.Listen)
	if h, p, err := net.SplitHostPort(cfg.Listen); err == nil {
		if h != "" && h != "0.0.0.0" && h != "::" && h != "[::]" {
			host = h
		}
		if n, convErr := strconv.Atoi(p); convErr == nil {
			port = n
		}
	}
	url := "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/healthz"

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		log.Error("自检失败", "url", url, "err", err)
		return 1
	}
	// 路由器按 Host 分发，所以自检也必须带上门户自己的域名。
	req.Host = cfg.PortalHost

	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		log.Error("自检失败", "url", url, "err", err)
		return 1
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		log.Error("自检失败", "url", url, "status", res.StatusCode)
		return 1
	}
	return 0
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lv}))
}

// logRequests 只记录非 200 的请求，避免导航页轮询把日志刷满。
func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if rec.status >= 400 {
			log.Warn("请求异常",
				"host", r.Host, "path", r.URL.Path, "status", rec.status,
				"ms", time.Since(start).Milliseconds())
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader {
		s.status = code
		s.wroteHeader = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }
