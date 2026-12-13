// Package config 汇总运行参数。所有参数都来自环境变量（Docker 友好），
// 并可用命令行参数覆盖，方便本地调试。
package config

import (
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 与 sites 包的默认端口区间保持一致（这里不 import sites，避免包依赖方向反过来）。
const (
	sitesMinPort = 20000
	sitesMaxPort = 29999
)

// Config 是 portal 的全部运行参数。
type Config struct {
	Listen                  string        // 例如 127.0.0.1:9000 —— 默认只绑回环
	DataDir                 string        // sites.json 所在目录
	BaseDomain              string        // example.com
	PortalHost              string        // intranet.example.com
	PublicScheme            string        // https
	PublicPort              int           // 对外端口；0 表示用协议默认（https:443 / http:80）
	LogLevel                string        // debug | info | warn | error
	AdminToken              string        // 管理接口令牌；为空则管理接口禁用
	AgentToken              string        // agent 接口令牌；为空则 agent 接口禁用
	UplinkUser              string        // ssh 上行账号（A 上的 tunnel 用户）
	UplinkHost              string        // A 的公网地址
	UplinkPort              int           // A 的 ssh 端口
	UplinkHostKeys          []string      // A 的 SSH host key（下发给 agent 写 known_hosts）
	AuthorizedKeysPath      string        // portal 直接维护的 authorized_keys 路径；空则不同步
	AgentDistDir            string        // agent 二进制目录（自动更新用）
	AgentUpdateMode         string        // auto | hold
	AgentMinSupported       string        // 低于该版本的 agent 必须更新（仅提示）
	AuthPassword            string        // PORTAL_PASSWORD；空则登录保护不启用
	AuthSessionSecret       string        // SESSION_SECRET；空则由密码派生会话密钥
	AuthSessionTTL          time.Duration // AUTH_SESSION_TTL，默认 168h
	AuthCookieDomain        string        // AUTH_COOKIE_DOMAIN；空则用 ".<BaseDomain>"
	StaticCacheTTL          time.Duration // STATIC_CACHE_TTL；站点静态资源缓存时长，0=关闭（默认 30m）
	StaticCacheImmutableTTL time.Duration // STATIC_CACHE_IMMUTABLE_TTL；内容哈希 URL 的缓存时长（默认 168h，0=跟随上一条）
	BrotliEnabled           bool          // COMPRESS_BROTLI；客户端支持 br 时优先用 brotli（默认开）
	PortMin                 int           // 站点端口分配区间下界
	PortMax                 int           // 站点端口分配区间上界
	Healthcheck             bool          // -healthcheck：自检后退出（给 distroless 的 HEALTHCHECK 用）
	ShowVersion             bool
	Version                 string
}

// Load 解析环境变量 + 命令行。返回的 Config 已完成默认值与校验。
func Load(args []string, version string) (*Config, error) {
	c := &Config{
		Listen:                  env("LISTEN", "127.0.0.1:9000"),
		DataDir:                 env("DATA_DIR", "./data"),
		BaseDomain:              env("BASE_DOMAIN", "example.com"),
		PortalHost:              env("PORTAL_HOST", "intranet.example.com"),
		PublicScheme:            env("PUBLIC_SCHEME", "https"),
		PublicPort:              envInt("PUBLIC_PORT", 0),
		LogLevel:                env("LOG_LEVEL", "info"),
		AdminToken:              env("ADMIN_TOKEN", ""),
		AgentToken:              env("AGENT_TOKEN", ""),
		UplinkUser:              env("UPLINK_USER", "tunnel"),
		UplinkHost:              env("UPLINK_HOST", ""),
		UplinkPort:              envInt("UPLINK_PORT", 22),
		AuthorizedKeysPath:      env("AUTHORIZED_KEYS_PATH", ""),
		AgentDistDir:            env("AGENT_DIST_DIR", ""),
		AgentUpdateMode:         strings.ToLower(env("AGENT_UPDATE_MODE", "auto")),
		AgentMinSupported:       env("AGENT_MIN_SUPPORTED", ""),
		AuthPassword:            env("PORTAL_PASSWORD", ""),
		AuthSessionSecret:       env("SESSION_SECRET", ""),
		AuthSessionTTL:          7 * 24 * time.Hour,
		AuthCookieDomain:        env("AUTH_COOKIE_DOMAIN", ""),
		StaticCacheTTL:          30 * time.Minute,
		StaticCacheImmutableTTL: 7 * 24 * time.Hour,
		BrotliEnabled:           env("COMPRESS_BROTLI", "1") != "0",
		PortMin:                 envInt("PORT_MIN", sitesMinPort),
		PortMax:                 envInt("PORT_MAX", sitesMaxPort),
		Version:                 version,
	}

	fs := flag.NewFlagSet("portal", flag.ContinueOnError)
	fs.StringVar(&c.Listen, "listen", c.Listen, "监听地址，默认只绑回环")
	fs.StringVar(&c.DataDir, "data", c.DataDir, "数据目录（sites.json）")
	fs.StringVar(&c.BaseDomain, "base-domain", c.BaseDomain, "站点根域，例如 example.com")
	fs.StringVar(&c.PortalHost, "portal-host", c.PortalHost, "门户自身域名")
	fs.StringVar(&c.PublicScheme, "public-scheme", c.PublicScheme, "对外协议（https）")
	fs.IntVar(&c.PublicPort, "public-port", c.PublicPort, "对外端口（0=协议默认；直连非 443 时必填，例如 8443）")
	fs.StringVar(&c.LogLevel, "log-level", c.LogLevel, "debug|info|warn|error")
	fs.StringVar(&c.AdminToken, "admin-token", c.AdminToken, "管理接口令牌（留空则禁用管理接口）")
	fs.StringVar(&c.AgentToken, "agent-token", c.AgentToken, "agent 接口令牌（留空则禁用 agent 接口）")
	fs.StringVar(&c.UplinkUser, "uplink-user", c.UplinkUser, "ssh 上行账号")
	fs.StringVar(&c.UplinkHost, "uplink-host", c.UplinkHost, "A 的公网地址")
	fs.IntVar(&c.UplinkPort, "uplink-port", c.UplinkPort, "A 的 ssh 端口")
	fs.StringVar(&c.AuthorizedKeysPath, "authorized-keys", c.AuthorizedKeysPath, "维护的 authorized_keys 路径（留空则不同步公钥）")
	fs.StringVar(&c.AgentDistDir, "agent-dist", c.AgentDistDir, "agent 二进制目录（留空则用 <data>/agent）")
	fs.StringVar(&c.AgentUpdateMode, "agent-update", c.AgentUpdateMode, "agent 自动更新开关：auto | hold")
	fs.StringVar(&c.AgentMinSupported, "agent-min", c.AgentMinSupported, "agent 最低支持版本（仅下发给客户端）")
	fs.IntVar(&c.PortMin, "port-min", c.PortMin, "站点端口区间下界")
	fs.IntVar(&c.PortMax, "port-max", c.PortMax, "站点端口区间上界")
	fs.BoolVar(&c.Healthcheck, "healthcheck", false, "自检后退出（供容器 HEALTHCHECK 使用）")
	fs.BoolVar(&c.ShowVersion, "version", false, "打印版本后退出")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	c.BaseDomain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(c.BaseDomain), "."))
	c.PortalHost = strings.ToLower(strings.TrimSpace(c.PortalHost))
	c.PublicScheme = strings.ToLower(c.PublicScheme)
	c.Listen = strings.TrimSpace(c.Listen)

	if c.BaseDomain == "" {
		return nil, fmt.Errorf("base-domain 不能为空")
	}
	if c.PublicScheme != "http" && c.PublicScheme != "https" {
		return nil, fmt.Errorf("public-scheme 只能是 http 或 https")
	}
	if c.PublicPort < 0 || c.PublicPort > 65535 {
		return nil, fmt.Errorf("public-port 不合法: %d", c.PublicPort)
	}
	if c.AgentUpdateMode != "auto" && c.AgentUpdateMode != "hold" {
		return nil, fmt.Errorf("agent-update 只能是 auto 或 hold")
	}
	if v := env("AUTH_SESSION_TTL", ""); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("AUTH_SESSION_TTL 不合法: %q", v)
		}
		c.AuthSessionTTL = d
	}
	if v := env("STATIC_CACHE_TTL", ""); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return nil, fmt.Errorf("STATIC_CACHE_TTL 不合法: %q（示例：30m、10m、0）", v)
		}
		c.StaticCacheTTL = d
	}
	if v := env("STATIC_CACHE_IMMUTABLE_TTL", ""); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return nil, fmt.Errorf("STATIC_CACHE_IMMUTABLE_TTL 不合法: %q（示例：168h、24h、0=跟随 STATIC_CACHE_TTL）", v)
		}
		c.StaticCacheImmutableTTL = d
	}
	// 0 表示「不单独延长」，跟默认 TTL 走；否则内容哈希资源会比默认更久。
	if c.StaticCacheImmutableTTL <= 0 {
		c.StaticCacheImmutableTTL = c.StaticCacheTTL
	}
	c.AuthCookieDomain = strings.TrimSpace(c.AuthCookieDomain)
	if c.AgentDistDir == "" {
		c.AgentDistDir = filepath.Join(c.DataDir, "agent")
	}

	// host key 来源：环境变量（多行/分号分隔）+ 默认文件（deploy/install.sh 从
	// /etc/ssh/ssh_host_*_key.pub 收集到 data/ 下）。文件优先补充，不覆盖 env。
	hostKeys := splitHostKeys(env("UPLINK_HOST_KEYS", ""))
	keysFile := env("UPLINK_HOST_KEYS_FILE", filepath.Join(c.DataDir, "uplink_host_keys"))
	if b, err := os.ReadFile(keysFile); err == nil {
		hostKeys = append(hostKeys, splitHostKeys(string(b))...)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("读取 UPLINK_HOST_KEYS_FILE（%s）失败: %w", keysFile, err)
	}
	c.UplinkHostKeys = dedupeStrings(hostKeys)
	if c.PortMin < 1024 || c.PortMax > 65535 || c.PortMax < c.PortMin {
		return nil, fmt.Errorf("port-min/port-max 不合法: %d-%d", c.PortMin, c.PortMax)
	}
	if !isLoopbackListen(c.Listen) {
		// 不禁止，但必须显式知道自己在干什么：门户不走 TLS，暴露到公网等于裸奔。
		fmt.Fprintf(os.Stderr, "警告: LISTEN=%s 不是回环地址，portal 本身不做 TLS，请确认前面有 cloudflared 之类的终结者\n", c.Listen)
	}
	return c, nil
}

// env 读环境变量，空值时回退默认值。
func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

func splitHostKeys(s string) []string {
	s = strings.ReplaceAll(s, "\r", "\n")
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ';' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func isLoopbackListen(listen string) bool {
	host := listen
	if i := strings.LastIndex(listen, ":"); i >= 0 {
		host = listen[:i]
	}
	host = strings.Trim(host, "[]")
	return host == "" || host == "127.0.0.1" || host == "localhost" || host == "::1"
}

// defaultPublicPort 返回协议默认端口。直连入口跑在 8443 之类的高位端口时，
// 生成的跳转/链接必须带上端口，否则浏览器会跑回 443（那时可能根本没有服务）。
func (c *Config) defaultPublicPort() int {
	if c.PublicScheme == "http" {
		return 80
	}
	return 443
}

// PublicAuthority 返回对外 host[:port]。
//
// 端口优先级：
//  1. 请求自带的端口（reqHost = "demo.example.com:8443"，直连高位端口时 Caddy 会原样带过来）；
//  2. PUBLIC_PORT（反代把端口吃掉了的时候用这个兜底）；
//  3. 协议默认端口 → 不带端口。
//
// 这样同一个进程可以同时服务"Cloudflare（443，Host 无端口）"和"直连 8443"两条入口，
// 各自生成正确的跳转地址。
func (c *Config) PublicAuthority(reqHost, host string) string {
	port := c.PublicPort
	if _, p, err := net.SplitHostPort(reqHost); err == nil && p != "" {
		if n, convErr := strconv.Atoi(p); convErr == nil {
			port = n
		}
	}
	if port == 0 || port == c.defaultPublicPort() {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// PublicURL 返回对外地址，例如 https://demo.example.com:8443。
func (c *Config) PublicURL(reqHost, host string) string {
	return c.PublicScheme + "://" + c.PublicAuthority(reqHost, host)
}

// ParsePort 从 listen 里取端口，供 -healthcheck 使用。
func ParsePort(listen string) int {
	i := strings.LastIndex(listen, ":")
	if i < 0 {
		return 0
	}
	p, _ := strconv.Atoi(listen[i+1:])
	return p
}
