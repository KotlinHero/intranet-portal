// Package auth 是门户自带的密码登录（替代 Cloudflare Access）。
//
// 设计：
//   - 单个共享密码（PORTAL_PASSWORD），常量时间比较；为空则登录保护不启用。
//   - 无状态会话：Cookie 里是「过期时间 + nonce + HMAC」，服务端不存 session。
//   - Cookie 默认作用域 .<base-domain>，所以登录后对门户和所有站点子域都有效。
//   - 失败按 IP 限速，避免共享密码被在线爆破。
//   - agent API 不走登录（它有自己的 AGENT_TOKEN），由 proxy 层豁免。
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CookieName 是会话 Cookie 的名字。
const CookieName = "intranet_portal_session"

const (
	maxFails   = 5
	failWindow = 15 * time.Minute
	blockFor   = 15 * time.Minute
)

// Config 是登录模块的配置。
type Config struct {
	Password     string        // PORTAL_PASSWORD；空表示不启用登录
	Secret       string        // SESSION_SECRET；空则由 Password+PortalHost 派生
	PortalHost   string        // intranet.example.com
	BaseDomain   string        // example.com
	CookieDomain string        // 默认 "."+BaseDomain；IP / localhost 时留空
	TTL          time.Duration // 会话有效期，默认 168h
	Secure       bool          // PUBLIC_SCHEME=https 时为 true
}

// Controller 处理登录、登出和会话校验。
type Controller struct {
	cfg Config
	key []byte
	log *slog.Logger

	mu       sync.Mutex
	attempts map[string]*attempt
	now      func() time.Time // 测试可替换
}

type attempt struct {
	fails        int
	first        time.Time
	blockedUntil time.Time
}

type loginData struct {
	Host       string
	Error      string
	Next       string
	AllowLogin bool
	TTL        string
}

var loginTmpl = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>登录 · 内网门户</title>
<style>
:root{color-scheme:dark}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:#0b1220;color:#e5e7eb;font-family:system-ui,-apple-system,"Segoe UI",sans-serif}
.card{width:min(92vw,22rem);background:#111a2e;border:1px solid #1f2b45;border-radius:14px;padding:1.6rem;box-shadow:0 20px 50px #0006}
h1{font-size:1.05rem;margin:0 0 .3rem;font-weight:600}
p.sub{margin:0 0 1.2rem;color:#94a3b8;font-size:.82rem;word-break:break-all}
label{display:block;font-size:.78rem;color:#94a3b8;margin-bottom:.4rem}
input[type=password]{width:100%;box-sizing:border-box;padding:.65rem .75rem;border-radius:8px;border:1px solid #263450;background:#0b1220;color:#e5e7eb;font-size:.95rem}
input:focus{outline:2px solid #3b82f6;outline-offset:1px}
button{margin-top:1rem;width:100%;padding:.65rem;border:0;border-radius:8px;background:#2563eb;color:#fff;font-size:.9rem;cursor:pointer}
button:hover{background:#1d4ed8}
.err{margin:0 0 1rem;padding:.55rem .7rem;border-radius:8px;background:#3f1d1d;color:#fca5a5;font-size:.8rem}
.foot{margin-top:1rem;color:#64748b;font-size:.72rem;text-align:center}
</style></head>
<body><form class="card" method="post" action="/login">
<h1>内网门户</h1>
<p class="sub">{{.Host}}</p>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
{{if .AllowLogin}}
<label for="password">访问密码</label>
<input id="password" name="password" type="password" autocomplete="current-password" autofocus required>
<input type="hidden" name="next" value="{{.Next}}">
<button type="submit">登录</button>
{{else}}<div class="err">未配置 PORTAL_PASSWORD，登录功能未启用。</div>{{end}}
<p class="foot">仅限内部使用 · 会话有效期 {{.TTL}}</p>
</form></body></html>`))

// New 构造 Controller。
func New(cfg Config, log *slog.Logger) *Controller {
	if cfg.TTL <= 0 {
		cfg.TTL = 7 * 24 * time.Hour
	}
	if cfg.CookieDomain == "" && cfg.BaseDomain != "" && !isLocalName(cfg.BaseDomain) {
		cfg.CookieDomain = "." + cfg.BaseDomain
	}
	if log == nil {
		log = slog.Default()
	}
	return &Controller{
		cfg:      cfg,
		key:      deriveKey(cfg),
		log:      log,
		attempts: map[string]*attempt{},
		now:      time.Now,
	}
}

// Enabled 表示是否启用了登录保护（没配密码就不拦）。
func (c *Controller) Enabled() bool { return c.cfg.Password != "" }

// TTL 返回会话有效期。
func (c *Controller) TTL() time.Duration { return c.cfg.TTL }

// CookieDomain 返回会话 Cookie 的作用域。
func (c *Controller) CookieDomain() string { return c.cfg.CookieDomain }

// Authenticated 判断请求是否带有有效的会话 Cookie。
func (c *Controller) Authenticated(r *http.Request) bool {
	if !c.Enabled() {
		return false
	}
	ck, err := r.Cookie(CookieName)
	if err != nil {
		return false
	}
	return c.verifyToken(ck.Value)
}

// ServeLogin 处理 GET/POST /login。
func (c *Controller) ServeLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		next := c.safeNext(r.URL.Query().Get("next"))
		if c.Authenticated(r) {
			http.Redirect(w, r, next, http.StatusFound)
			return
		}
		c.render(w, http.StatusOK, loginData{
			Host:       c.cfg.PortalHost,
			Next:       next,
			AllowLogin: c.Enabled(),
			TTL:        c.cfg.TTL.String(),
		})
	case http.MethodHead:
		// 只回头部，方便 curl -I / 监控探活。
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.WriteHeader(http.StatusOK)
	case http.MethodPost:
		c.doLogin(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (c *Controller) doLogin(w http.ResponseWriter, r *http.Request) {
	if !c.Enabled() {
		c.render(w, http.StatusServiceUnavailable, loginData{
			Host:  c.cfg.PortalHost,
			Error: "未配置 PORTAL_PASSWORD，登录功能未启用",
			TTL:   c.cfg.TTL.String(),
		})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		c.render(w, http.StatusBadRequest, loginData{
			Host: c.cfg.PortalHost, Error: "提交格式不正确", AllowLogin: true, TTL: c.cfg.TTL.String(),
		})
		return
	}
	next := c.safeNext(r.PostFormValue("next"))
	ip := clientIP(r)

	if ok, wait := c.allow(ip, c.now()); !ok {
		c.log.Warn("登录被限速", "ip", ip, "wait", wait.String())
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		c.render(w, http.StatusTooManyRequests, loginData{
			Host: c.cfg.PortalHost, Error: "尝试次数过多，请稍后再试",
			Next: next, AllowLogin: true, TTL: c.cfg.TTL.String(),
		})
		return
	}

	got := []byte(r.PostFormValue("password"))
	want := []byte(c.cfg.Password)
	gotHash := sha256.Sum256(got)
	wantHash := sha256.Sum256(want)
	if subtle.ConstantTimeCompare(gotHash[:], wantHash[:]) != 1 {
		c.fail(ip, c.now())
		c.log.Warn("登录失败", "ip", ip, "next", next)
		c.render(w, http.StatusUnauthorized, loginData{
			Host: c.cfg.PortalHost, Error: "密码不正确",
			Next: next, AllowLogin: true, TTL: c.cfg.TTL.String(),
		})
		return
	}

	c.reset(ip)
	c.setCookie(w, c.newToken(c.now()))
	c.log.Info("登录成功", "ip", ip, "next", next)
	http.Redirect(w, r, next, http.StatusFound)
}

// ServeLogout 清除会话并回到登录页。
func (c *Controller) ServeLogout(w http.ResponseWriter, r *http.Request) {
	c.clearCookie(w)
	http.Redirect(w, r, "/login", http.StatusFound)
}

func (c *Controller) render(w http.ResponseWriter, code int, data loginData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.WriteHeader(code)
	if err := loginTmpl.Execute(w, data); err != nil {
		c.log.Error("渲染登录页失败", "err", err)
	}
}

func (c *Controller) setCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		Domain:   c.cfg.CookieDomain,
		MaxAge:   int(c.cfg.TTL.Seconds()),
		Expires:  c.now().Add(c.cfg.TTL),
		HttpOnly: true,
		Secure:   c.cfg.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (c *Controller) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		Domain:   c.cfg.CookieDomain,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		Secure:   c.cfg.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (c *Controller) newToken(now time.Time) string {
	exp := now.Add(c.cfg.TTL).Unix()
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		panic("auth: crypto/rand 不可用: " + err.Error())
	}
	payload := fmt.Sprintf("%d.%s", exp, base64.RawURLEncoding.EncodeToString(nonce))
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c *Controller) verifyToken(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || c.now().Unix() >= exp {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	return hmac.Equal(sig, mac.Sum(nil))
}

// safeNext 只允许站内/本站子域的跳转，挡住开放重定向。
func (c *Controller) safeNext(next string) string {
	next = strings.TrimSpace(next)
	if next == "" {
		return "/"
	}
	if strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//") {
		return next
	}
	u, err := url.Parse(next)
	if err != nil || u.Host == "" {
		return "/"
	}
	host := strings.ToLower(u.Hostname())
	allowed := host == strings.ToLower(c.cfg.PortalHost) ||
		(c.cfg.BaseDomain != "" && strings.HasSuffix(host, "."+strings.ToLower(c.cfg.BaseDomain)))
	if !allowed {
		return "/"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "/"
	}
	if c.cfg.Secure {
		u.Scheme = "https"
	}
	return u.String()
}

func (c *Controller) allow(ip string, now time.Time) (bool, time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gcLocked(now)
	a := c.attempts[ip]
	if a == nil {
		return true, 0
	}
	if now.Before(a.blockedUntil) {
		return false, a.blockedUntil.Sub(now)
	}
	return true, 0
}

func (c *Controller) fail(ip string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gcLocked(now)
	a := c.attempts[ip]
	if a == nil || now.Sub(a.first) > failWindow {
		c.attempts[ip] = &attempt{fails: 1, first: now}
		return
	}
	a.fails++
	if a.fails >= maxFails {
		a.blockedUntil = now.Add(blockFor)
		a.fails = 0
		a.first = now
	}
}

func (c *Controller) reset(ip string) {
	c.mu.Lock()
	delete(c.attempts, ip)
	c.mu.Unlock()
}

func (c *Controller) gcLocked(now time.Time) {
	if len(c.attempts) <= 4096 {
		return
	}
	for ip, a := range c.attempts {
		if now.Sub(a.first) > time.Hour && now.After(a.blockedUntil) {
			delete(c.attempts, ip)
		}
	}
}

func deriveKey(cfg Config) []byte {
	h := sha256.New()
	_, _ = h.Write([]byte("intranet-portal/session/v1\x00"))
	_, _ = h.Write([]byte(cfg.Secret))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(cfg.Password))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(cfg.PortalHost))
	return h.Sum(nil)
}

func clientIP(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); net.ParseIP(v) != nil {
		return v
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func isLocalName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	return net.ParseIP(strings.Trim(name, "[]")) != nil
}
