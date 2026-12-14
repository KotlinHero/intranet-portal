package proxy

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/sites"
	"github.com/andybalholm/brotli"
)

func unbrotliAll(t *testing.T, body []byte) string {
	t.Helper()
	b, err := io.ReadAll(brotli.NewReader(bytes.NewReader(body)))
	if err != nil {
		t.Fatalf("响应不是合法 brotli: %v", err)
	}
	return string(b)
}

// 客户端同时支持 br 和 gzip 时优先 br：同样内容更小，过的隧道更窄。
func TestSitePrefersBrotli(t *testing.T) {
	body := strings.Repeat("var a = 1;\n", 500)
	h, _ := newCachingHandlerOpts(t, 0, func(cfg *config.Config, _ *sites.Site) { cfg.BrotliEnabled = true },
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = io.WriteString(w, body)
		})

	rr := siteGet(h, "/app/ext-all.js", map[string]string{"Accept-Encoding": "gzip, deflate, br"})
	if got := rr.Header().Get("Content-Encoding"); got != "br" {
		t.Fatalf("Content-Encoding = %q，期望 br", got)
	}
	if got := unbrotliAll(t, rr.Body.Bytes()); got != body {
		t.Fatalf("解压后的内容不一致（%d 字节 vs %d）", len(got), len(body))
	}
	if !strings.Contains(rr.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("应带 Vary: Accept-Encoding，得到 %q", rr.Header().Get("Vary"))
	}
}

// 只支持 gzip 的客户端（老浏览器、命令行工具）必须还能用。
func TestSiteGzipWhenBrotliNotAccepted(t *testing.T) {
	body := strings.Repeat("var a = 1;\n", 500)
	h, _ := newCachingHandlerOpts(t, 0, func(cfg *config.Config, _ *sites.Site) { cfg.BrotliEnabled = true },
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = io.WriteString(w, body)
		})

	rr := siteGet(h, "/app/ext-all.js", map[string]string{"Accept-Encoding": "gzip"})
	if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q，期望 gzip", got)
	}
	if got := gunzipAll(t, rr); got != body {
		t.Fatalf("解压后的内容不一致（%d 字节 vs %d）", len(got), len(body))
	}
}

// COMPRESS_BROTLI=0 时退回旧行为：即使客户端要 br 也只发 gzip。
func TestSiteBrotliOptOut(t *testing.T) {
	body := strings.Repeat("var a = 1;\n", 500)
	h, _ := newCachingHandlerOpts(t, 0, func(cfg *config.Config, _ *sites.Site) { cfg.BrotliEnabled = false },
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = io.WriteString(w, body)
		})

	rr := siteGet(h, "/app/ext-all.js", map[string]string{"Accept-Encoding": "gzip, deflate, br"})
	if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("关掉 brotli 后应回退 gzip，得到 %q", got)
	}
}

// 缓存命中走的是另一条压缩路径（compressForClient），也要能用 br。
func TestCacheHitUsesBrotli(t *testing.T) {
	body := strings.Repeat("var a = 1;\n", 500)
	h, hits := newCachingHandlerOpts(t, time.Minute, func(cfg *config.Config, _ *sites.Site) { cfg.BrotliEnabled = true },
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = io.WriteString(w, body)
		})

	for i := 0; i < 2; i++ {
		rr := siteGet(h, "/app/ext-all.js", map[string]string{"Accept-Encoding": "br"})
		if got := rr.Header().Get("Content-Encoding"); got != "br" {
			t.Fatalf("第 %d 次 Content-Encoding = %q，期望 br", i+1, got)
		}
		if got := unbrotliAll(t, rr.Body.Bytes()); got != body {
			t.Fatalf("第 %d 次解压后内容不一致", i+1)
		}
	}
	if got := *hits; got != 1 {
		t.Fatalf("第二次应命中缓存，上游实际被请求 %d 次", got)
	}
}
