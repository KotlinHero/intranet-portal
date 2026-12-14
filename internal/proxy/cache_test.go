package proxy

import (
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

// newCachingHandler 起一个假上游，把它登记成 demo.example.com 的站点。
// ttl<=0 表示不启用静态缓存。
func newCachingHandler(t *testing.T, ttl time.Duration, upstream http.HandlerFunc) (*Handler, *int32) {
	return newCachingHandlerOpts(t, ttl, nil, upstream)
}

// newCachingHandlerOpts 与 newCachingHandler 相同，但允许测试改配置和站点字段
// （例如打开 brotli、给站点挂 CSP）。
func newCachingHandlerOpts(t *testing.T, ttl time.Duration, tweak func(*config.Config, *sites.Site), upstream http.HandlerFunc) (*Handler, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		upstream(w, r)
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	store, err := sites.Open(filepath.Join(t.TempDir(), "sites.json"), 1024, 65535)
	if err != nil {
		t.Fatal(err)
	}
	site := sites.Site{Slug: "demo", Name: "Demo", Target: "192.168.1.10:8080", LocalPort: port, Enabled: true}
	cfg := &config.Config{
		PortalHost:     "intranet.example.com",
		BaseDomain:     "example.com",
		PublicScheme:   "https",
		StaticCacheTTL: ttl,
	}
	if ttl > 0 {
		cfg.StaticCacheImmutableTTL = 24 * time.Hour
	}
	if tweak != nil {
		tweak(cfg, &site)
	}
	if err := store.Save([]sites.Site{site}); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(cfg, store, log, http.NotFoundHandler()), &hits
}

func siteGet(h http.Handler, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "https://demo.example.com"+path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func gunzipAll(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(rr.Body.Bytes()))
	if err != nil {
		t.Fatalf("响应不是合法 gzip: %v", err)
	}
	defer zr.Close()
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("解压失败: %v", err)
	}
	return string(b)
}

// 上游把 .js 当 application/octet-stream 发（实测 ext-all.js 就是这样），Tomcat 不会压，
// 门户必须自己兜底，否则几百 KB 原样过隧道。
func TestSiteCompressesOctetStreamJS(t *testing.T) {
	body := strings.Repeat("var a = 1;\n", 500) // ~5 KB
	h, _ := newCachingHandler(t, 0, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = io.WriteString(w, body)
	})

	rr := siteGet(h, "/app/ext-all.js", map[string]string{"Accept-Encoding": "gzip, deflate, br"})
	if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q，期望 gzip（响应头 %v）", got, rr.Header())
	}
	if got := rr.Header().Get("Content-Length"); got != "" {
		t.Fatalf("压缩后不该保留 Content-Length，得到 %q", got)
	}
	if got := gunzipAll(t, rr); got != body {
		t.Fatalf("解压后的内容不一致（%d 字节 vs %d）", len(got), len(body))
	}
}

// 小响应/已压过的响应/客户端不收 gzip 时都不能乱压。
func TestSiteSkipsCompressionWhenIneligible(t *testing.T) {
	small := "var a = 1;"
	h, _ := newCachingHandler(t, 0, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, small)
	})
	if rr := siteGet(h, "/app/small.js", map[string]string{"Accept-Encoding": "gzip"}); rr.Header().Get("Content-Encoding") != "" {
		t.Fatalf("小于 1KB 的响应不该压，得到 %q", rr.Header().Get("Content-Encoding"))
	}
	if rr := siteGet(h, "/app/ext-all.js", nil); rr.Header().Get("Content-Encoding") != "" {
		t.Fatalf("客户端没发 Accept-Encoding 时不该压，得到 %q", rr.Header().Get("Content-Encoding"))
	}

	png, _ := newCachingHandler(t, 0, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(bytes.Repeat([]byte{0x89, 0x50, 0x4e, 0x47}, 1000))
	})
	if rr := siteGet(png, "/img/logo.png", map[string]string{"Accept-Encoding": "gzip"}); rr.Header().Get("Content-Encoding") != "" {
		t.Fatalf("png 不该压，得到 %q", rr.Header().Get("Content-Encoding"))
	}
}

// 已经带 Content-Encoding 的响应不能再压一层。
func TestSiteDoesNotDoubleCompress(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(strings.Repeat("a", 4000)))
	_ = zw.Close()
	h, _ := newCachingHandler(t, 0, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(buf.Bytes())
	})
	rr := siteGet(h, "/app/ext-all.css", map[string]string{"Accept-Encoding": "gzip"})
	if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q", got)
	}
	if !bytes.Equal(rr.Body.Bytes(), buf.Bytes()) {
		t.Fatal("上游已经压过的响应被门户又压了一遍")
	}
}

// 第二次访问同一个静态资源不再回源，并且带上浏览器缓存头/ETag；带 If-None-Match 回 304。
func TestSiteCachesStaticAsset(t *testing.T) {
	body := strings.Repeat("console.log(1);\n", 300)
	h, hits := newCachingHandler(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-cache, no-store, max-age=0")
		w.Header().Set("Pragma", "no-cache")
		_, _ = io.WriteString(w, body)
	})

	first := siteGet(h, "/app/main.js", map[string]string{"Accept-Encoding": "gzip"})
	if atomic.LoadInt32(hits) != 1 {
		t.Fatalf("首次请求应回源一次，实际 %d", *hits)
	}
	if cc := first.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=60") {
		t.Fatalf("首次响应应改写 Cache-Control，得到 %q", cc)
	}

	second := siteGet(h, "/app/main.js", map[string]string{"Accept-Encoding": "gzip"})
	if atomic.LoadInt32(hits) != 1 {
		t.Fatalf("第二次请求不该回源（浪费隧道带宽），实际回源 %d 次", *hits)
	}
	etag := second.Header().Get("ETag")
	if etag == "" {
		t.Fatal("缓存命中的响应必须有 ETag")
	}
	if got := gunzipAll(t, second); got != body {
		t.Fatalf("缓存内容不一致（%d 字节）", len(got))
	}

	third := siteGet(h, "/app/main.js", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": etag})
	if third.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match 命中应回 304，得到 %d", third.Code)
	}
	if third.Body.Len() != 0 {
		t.Fatalf("304 不该有响应体，得到 %d 字节", third.Body.Len())
	}
	if atomic.LoadInt32(hits) != 1 {
		t.Fatalf("304 不该回源，实际 %d", *hits)
	}
}

// 缓存关掉（STATIC_CACHE_TTL=0）时行为要和以前完全一样。
func TestSiteCacheDisabled(t *testing.T) {
	h, hits := newCachingHandler(t, 0, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, strings.Repeat("a", 4000))
	})
	for i := 0; i < 2; i++ {
		rr := siteGet(h, "/app/a.css", nil)
		if cc := rr.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("缓存关闭时不该改写 Cache-Control，得到 %q", cc)
		}
	}
	if atomic.LoadInt32(hits) != 2 {
		t.Fatalf("缓存关闭时每次都要回源，实际 %d", *hits)
	}
}

// 页面（html）不缓存：内网老系统的入口页是后端动态生成的，缓存会把登录态/按钮状态冻住。
func TestSiteDoesNotCacheHTML(t *testing.T) {
	h, hits := newCachingHandler(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>动态页面</html>")
	})
	for i := 0; i < 2; i++ {
		siteGet(h, "/app/index.html", nil)
	}
	if atomic.LoadInt32(hits) != 2 {
		t.Fatalf("html 不该进缓存，实际回源 %d 次", *hits)
	}
}

// 缓存里存的是 gzip 响应时，不接受 gzip 的客户端要回源，不能把 gzip 原样塞给它。
func TestSiteCacheFallsBackForNonGzipClient(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(strings.Repeat("b", 4000)))
	_ = zw.Close()
	gzBody := buf.Bytes()
	h, hits := newCachingHandler(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(gzBody)
	})
	siteGet(h, "/app/b.css", map[string]string{"Accept-Encoding": "gzip"})
	rr := siteGet(h, "/app/b.css", nil)
	if atomic.LoadInt32(hits) != 2 {
		t.Fatalf("不收 gzip 的客户端应回源，实际 %d", *hits)
	}
	if rr.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("回源后应按上游原样返回")
	}
}

func TestStaticCacheTTLExpires(t *testing.T) {
	c := newStaticCache(time.Minute, 10*time.Minute, 1024, 4096)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.put("demo|/a.js", http.Header{}, []byte("body"), 0)
	if _, ok := c.get("demo|/a.js"); !ok {
		t.Fatal("刚写入应命中")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := c.get("demo|/a.js"); ok {
		t.Fatal("过期后不该命中")
	}

	c.put("demo|/big.js", http.Header{}, bytes.Repeat([]byte("x"), 2000), 0)
	if c.len() != 0 {
		t.Fatalf("超过 maxEntry 的响应不该进缓存，实际 %d 条", c.len())
	}
}

func TestEtagMatches(t *testing.T) {
	cases := []struct {
		header, etag string
		want         bool
	}{
		{`"abc"`, `"abc"`, true},
		{`W/"abc"`, `"abc"`, true},
		{`"x", "abc"`, `"abc"`, true},
		{`"nope"`, `"abc"`, false},
		{`*`, `"abc"`, true},
	}
	for _, c := range cases {
		if got := etagMatches(c.header, c.etag); got != c.want {
			t.Fatalf("etagMatches(%q, %q) = %v，期望 %v", c.header, c.etag, got, c.want)
		}
	}
}

// 只有 GET/HEAD 能命中缓存：POST 到同一个 URI 必须真的到上游（否则写操作会"成功"但没发生）。
func TestSiteCacheNotUsedForPost(t *testing.T) {
	h, hits := newCachingHandler(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, strings.Repeat("x", 4000))
	})
	siteGet(h, "/app/action.js", map[string]string{"Accept-Encoding": "gzip"})
	if atomic.LoadInt32(hits) != 1 {
		t.Fatalf("首次 GET 应回源，实际 %d", *hits)
	}

	req := httptest.NewRequest(http.MethodPost, "https://demo.example.com/app/action.js", strings.NewReader("a=1"))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if atomic.LoadInt32(hits) != 2 {
		t.Fatalf("POST 不能被缓存命中，实际回源 %d 次", *hits)
	}
}

// json/xml 可能是个性化数据，不按静态资源缓存。
func TestSiteDoesNotCacheJSON(t *testing.T) {
	h, hits := newCachingHandler(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"user\":\"a\"}")
	})
	for i := 0; i < 2; i++ {
		siteGet(h, "/api/site/data.json", nil)
	}
	if atomic.LoadInt32(hits) != 2 {
		t.Fatalf("json 不该进缓存，实际回源 %d 次", *hits)
	}
}
