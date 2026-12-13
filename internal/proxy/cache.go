package proxy

// 静态资源缓存：站点机的上行只有几十 KB/s，链路本身改不了，那就别重复传。
//
// 两层收益：
//  1. 门户缓存：同一个 URI 第二次访问不再过隧道（三个系统的主 JS/CSS/图片都是几百 KB）；
//  2. 浏览器缓存：上游几乎都给 Cache-Control: no-store / Pragma: no-cache，
//     所以每次刷新都重下。这里对静态资源改成 private,max-age=TTL，并给 ETag 支持 304。
//
// 只缓存 GET 200、静态后缀/图片/字体、无 Set-Cookie、体积受限的响应；TTL 到期即失效，
// 门户会重新从上游取。所以上游换版本最多滞后一个 TTL（默认 30 分钟）。

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultCacheMaxEntry = 8 << 20  // 单个响应 8 MB
	defaultCacheMaxTotal = 96 << 20 // 全部门户合计 96 MB
)

// staticAssetExt 是允许进缓存的扩展名（页面类 .html 故意不在内：它通常由后端动态生成）。
var staticAssetExt = map[string]bool{
	".js": true, ".mjs": true, ".jsc": true, ".css": true, ".map": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".ico": true, ".bmp": true, ".svg": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
}

// isStaticAsset 判断响应是不是"可以复用"的静态资源。扩展名优先，MIME 兜底。
func isStaticAsset(reqPath, contentType string) bool {
	ext := strings.ToLower(path.Ext(reqPath))
	if staticAssetExt[ext] {
		return true
	}
	if i := strings.IndexByte(contentType, ';'); i >= 0 {
		contentType = contentType[:i]
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	switch {
	case strings.HasPrefix(ct, "image/"), strings.HasPrefix(ct, "font/"):
		return true
	case ct == "text/css", ct == "text/javascript", ct == "application/javascript",
		ct == "application/x-javascript", ct == "image/svg+xml":
		return true
	}
	return false
}

type cacheEntry struct {
	header   http.Header
	body     []byte
	etag     string
	expires  time.Time
	lastUsed time.Time
	maxAge   time.Duration // 命中时下发给浏览器的 max-age（内容哈希资源用长 TTL）
}

func (e *cacheEntry) size() int64 { return int64(len(e.body)) + 1024 }

// staticCache 是门户内的静态资源缓存（进程内存，按 URI 键）。
type staticCache struct {
	ttl          time.Duration
	immutableTTL time.Duration // 内容哈希 URL 用的长 TTL（见 immutable.go）
	maxEntry     int64
	maxTotal     int64

	mu      sync.Mutex
	entries map[string]*cacheEntry
	total   int64
	now     func() time.Time
}

func newStaticCache(ttl, immutableTTL time.Duration, maxEntry, maxTotal int64) *staticCache {
	if ttl <= 0 {
		return nil
	}
	if immutableTTL <= 0 {
		immutableTTL = ttl
	}
	if maxEntry <= 0 {
		maxEntry = defaultCacheMaxEntry
	}
	if maxTotal <= 0 {
		maxTotal = defaultCacheMaxTotal
	}
	return &staticCache{
		ttl:          ttl,
		immutableTTL: immutableTTL,
		maxEntry:     maxEntry,
		maxTotal:     maxTotal,
		entries:      map[string]*cacheEntry{},
		now:          time.Now,
	}
}

func (c *staticCache) get(key string) (*cacheEntry, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	now := c.now()
	if !now.Before(e.expires) {
		c.removeLocked(key)
		return nil, false
	}
	e.lastUsed = now
	return e, true
}

func (c *staticCache) put(key string, header http.Header, body []byte, maxAge time.Duration) {
	if c == nil || len(body) == 0 || int64(len(body)) > c.maxEntry {
		return
	}
	if maxAge <= 0 {
		maxAge = c.ttl
	}
	sum := sha256.Sum256(body)
	ent := &cacheEntry{
		header:   header.Clone(),
		body:     append([]byte(nil), body...),
		etag:     `"` + hex.EncodeToString(sum[:8]) + `"`,
		expires:  c.now().Add(maxAge),
		lastUsed: c.now(),
		maxAge:   maxAge,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; exists {
		c.removeLocked(key)
	}
	for c.total+ent.size() > c.maxTotal && len(c.entries) > 0 {
		oldestKey := ""
		var oldest time.Time
		for k, e := range c.entries {
			if oldestKey == "" || e.lastUsed.Before(oldest) {
				oldestKey, oldest = k, e.lastUsed
			}
		}
		c.removeLocked(oldestKey)
	}
	c.entries[key] = ent
	c.total += ent.size()
}

func (c *staticCache) remove(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removeLocked(key)
}

func (c *staticCache) removeLocked(key string) {
	if e, ok := c.entries[key]; ok {
		c.total -= e.size()
		delete(c.entries, key)
	}
}

func (c *staticCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*cacheEntry{}
	c.total = 0
}

func (c *staticCache) len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// cacheKey 把站点和完整 URI（含 query）拼成键；不同站点的同名路径不能串。
func cacheKey(slug, requestURI string) string { return slug + "|" + requestURI }

// serveFromCache 命中就直接回。返回 false 表示这个缓存条目对本次请求不可用（例如
// 客户端不收 gzip，而缓存的是 gzip 响应），调用方照常走隧道。
func (h *Handler) serveFromCache(w http.ResponseWriter, r *http.Request, ent *cacheEntry) bool {
	enc := strings.ToLower(strings.TrimSpace(ent.header.Get("Content-Encoding")))
	gzOK := acceptsGzip(r)
	if enc == "gzip" && !gzOK {
		return false
	}

	hdr := w.Header()
	for k, vv := range ent.header {
		hdr[k] = append([]string(nil), vv...)
	}
	ttlSeconds := int(h.static.ttl / time.Second)
	hdr.Set("ETag", ent.etag)
	// 内容哈希资源存的是长 TTL；其余仍是默认 TTL。命中时按存下来的值下发。
	if ent.maxAge > 0 {
		ttlSeconds = int(ent.maxAge / time.Second)
	}
	hdr.Set("Cache-Control", fmt.Sprintf("private, max-age=%d", ttlSeconds))
	hdr.Del("Pragma")
	hdr.Del("Expires")

	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatches(inm, ent.etag) {
		hdr.Del("Content-Length")
		hdr.Del("Content-Encoding")
		w.WriteHeader(http.StatusNotModified)
		return true
	}

	body := ent.body
	if enc == "" {
		// 缓存里存的是上游原始字节，按客户端支持的编码现压（br 优先）。
		if zb, zenc := compressForClient(r, ent.body, hdr.Get("Content-Type"), r.URL.Path, h.brotli); zb != nil {
			body = zb
			hdr.Set("Content-Encoding", zenc)
			addVary(hdr, "Accept-Encoding")
		}
	} else {
		addVary(hdr, "Accept-Encoding")
	}
	hdr.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
	return true
}

// etagMatches 按 ETag 列表匹配（If-None-Match 允许逗号分隔和弱前缀）。
func etagMatches(header, etag string) bool {
	if header == "*" {
		return true
	}
	want := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(part), "W/") == want {
			return true
		}
	}
	return false
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	// 与在线压缩保持同一档（DefaultCompression）：缓存命中时链路只剩浏览器那一段，
	// BestSpeed 会把 200 KB 变成 245 KB，白占带宽。
	zw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// captureKey 用于把 responseCapture 从 serveSite 传到 ModifyResponse。
type captureKey struct{}

// responseCapture 边转发边抄一份响应体（有上限），请求结束后写进缓存。
type responseCapture struct {
	limit int64

	// maxAge 是这次请求该用的缓存时长（内容哈希资源更长），由 serveSite 决定。
	maxAge time.Duration

	mu       sync.Mutex
	buf      bytes.Buffer
	overflow bool
	done     bool

	header http.Header // 命中条件满足时由 ModifyResponse 填
}

func newResponseCapture(limit int64, maxAge time.Duration) *responseCapture {
	return &responseCapture{limit: limit, maxAge: maxAge}
}

func (c *responseCapture) write(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.overflow {
		return
	}
	if int64(c.buf.Len()+len(p)) > c.limit {
		c.overflow = true
		c.buf.Reset()
		return
	}
	c.buf.Write(p)
}

func (c *responseCapture) markDone() {
	c.mu.Lock()
	c.done = true
	c.mu.Unlock()
}

// snapshot 返回抄到的内容；只有完整读完且没超限才算数。
func (c *responseCapture) snapshot() (http.Header, []byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.done || c.overflow || c.header == nil {
		return nil, nil, false
	}
	return c.header, append([]byte(nil), c.buf.Bytes()...), true
}

// captureBody 是套在上游响应体外面的抄写器。
type captureBody struct {
	rc  io.ReadCloser
	cap *responseCapture
}

func (b *captureBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.cap.write(p[:n])
	}
	if err == io.EOF {
		b.cap.markDone()
	}
	return n, err
}

func (b *captureBody) Close() error { return b.rc.Close() }

// sanitizeCacheHeader 去掉不能复用的头（逐跳/会话/长度/服务端自己会写的）。
func sanitizeCacheHeader(h http.Header) {
	for _, k := range []string{
		"Content-Length", "Connection", "Keep-Alive", "Proxy-Connection",
		"Transfer-Encoding", "Trailer", "Upgrade", "Date", "Set-Cookie",
		"Cache-Control", "Expires", "Pragma", "Vary", "Server",
	} {
		h.Del(k)
	}
}

// cacheableResponse 判断这个上游响应能不能进缓存。
func (h *Handler) cacheableResponse(res *http.Response) bool {
	if h.static == nil || res == nil || res.Request == nil {
		return false
	}
	if res.StatusCode != http.StatusOK || res.Request.Method != http.MethodGet {
		return false
	}
	if res.Header.Get("Set-Cookie") != "" || res.Header.Get("Content-Range") != "" {
		return false
	}
	if res.ContentLength > h.static.maxEntry {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(res.Header.Get("Content-Encoding"))) {
	case "", "identity", "gzip":
	default:
		return false // br/zstd 之类不缓存：没法对不支持它的客户端降级
	}
	return isStaticAsset(res.Request.URL.Path, res.Header.Get("Content-Type"))
}

// captureResponse 在 ModifyResponse 里决定是否抄一份，并给浏览器补上缓存头。
func (h *Handler) captureResponse(res *http.Response) {
	if h.static == nil || res == nil || res.Request == nil {
		return
	}
	cap, _ := res.Request.Context().Value(captureKey{}).(*responseCapture)
	if cap == nil || !h.cacheableResponse(res) {
		return
	}
	hdr := res.Header.Clone()
	sanitizeCacheHeader(hdr)
	cap.header = hdr
	res.Body = &captureBody{rc: res.Body, cap: cap}

	// 上游普遍写 no-store/no-cache：不覆盖的话浏览器每次刷新都重下几百 KB。
	maxAge := cap.maxAge
	if maxAge <= 0 {
		maxAge = h.static.ttl
	}
	res.Header.Set("Cache-Control", fmt.Sprintf("private, max-age=%d", int(maxAge/time.Second)))
	res.Header.Del("Pragma")
	res.Header.Del("Expires")
}

// withCapture 在请求里挂一个抄写器（缓存关闭时不挂）。
func (h *Handler) withCapture(r *http.Request, maxAge time.Duration) *http.Request {
	if h.static == nil || r.Method != http.MethodGet {
		return r
	}
	if r.Header.Get("Range") != "" {
		return r
	}
	cap := newResponseCapture(h.static.maxEntry, maxAge)
	return r.WithContext(context.WithValue(r.Context(), captureKey{}, cap))
}

// finishCapture 在反代返回后落盘（异常/中断的响应不落）。
func (h *Handler) finishCapture(cap *responseCapture, slug, requestURI string) {
	if h.static == nil || cap == nil {
		return
	}
	header, body, ok := cap.snapshot()
	if !ok {
		return
	}
	h.static.put(cacheKey(slug, requestURI), header, body, cap.maxAge)
}
