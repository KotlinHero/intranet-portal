// Package config 汇总运行参数。所有参数都来自环境变量（Docker 友好），
// 并可用命令行参数覆盖，方便本地调试。
package config

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config 是 portal 的全部运行参数。
type Config struct {
	Listen       string // 例如 127.0.0.1:9000 —— 默认只绑回环
	DataDir      string // sites.json 所在目录
	BaseDomain   string // example.com
	PortalHost   string // intranet.example.com
	PublicScheme string // https
	LogLevel     string // debug | info | warn | error
	Healthcheck  bool   // -healthcheck：自检后退出（给 distroless 的 HEALTHCHECK 用）
	ShowVersion  bool
	Version      string
}

// Load 解析环境变量 + 命令行。返回的 Config 已完成默认值与校验。
func Load(args []string, version string) (*Config, error) {
	c := &Config{
		Listen:       env("LISTEN", "127.0.0.1:9000"),
		DataDir:      env("DATA_DIR", "./data"),
		BaseDomain:   env("BASE_DOMAIN", "example.com"),
		PortalHost:   env("PORTAL_HOST", "intranet.example.com"),
		PublicScheme: env("PUBLIC_SCHEME", "https"),
		LogLevel:     env("LOG_LEVEL", "info"),
		Version:      version,
	}

	fs := flag.NewFlagSet("portal", flag.ContinueOnError)
	fs.StringVar(&c.Listen, "listen", c.Listen, "监听地址，默认只绑回环")
	fs.StringVar(&c.DataDir, "data", c.DataDir, "数据目录（sites.json）")
	fs.StringVar(&c.BaseDomain, "base-domain", c.BaseDomain, "站点根域，例如 example.com")
	fs.StringVar(&c.PortalHost, "portal-host", c.PortalHost, "门户自身域名")
	fs.StringVar(&c.PublicScheme, "public-scheme", c.PublicScheme, "对外协议（https）")
	fs.StringVar(&c.LogLevel, "log-level", c.LogLevel, "debug|info|warn|error")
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
	if !isLoopbackListen(c.Listen) {
		// 不禁止，但必须显式知道自己在干什么：门户不走 TLS，暴露到公网等于裸奔。
		fmt.Fprintf(os.Stderr, "警告: LISTEN=%s 不是回环地址，portal 本身不做 TLS，请确认前面有 cloudflared 之类的终结者\n", c.Listen)
	}
	return c, nil
}

// env 读环境变量，空值时回退默认值。
func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

func isLoopbackListen(listen string) bool {
	host := listen
	if i := strings.LastIndex(listen, ":"); i >= 0 {
		host = listen[:i]
	}
	host = strings.Trim(host, "[]")
	return host == "" || host == "127.0.0.1" || host == "localhost" || host == "::1"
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
