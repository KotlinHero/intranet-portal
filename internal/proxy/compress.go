// 响应压缩：隧道带宽是真正的瓶颈。
//
// 站点机的上行（实测 30–70 KB/s）比 RTT 贵得多：717 KB 的 ext-all.js 要传十几秒。
// 上游 Tomcat 只按 MIME 压缩，而这个文件是以 application/octet-stream 发出来的，
// 于是门户把 717 KB 原样推到浏览器。这里在门户侧按扩展名兜底压缩。
//
// 客户端支持 br 时优先用 brotli（见 brotli.go）：JS/CSS 通常再小 15–20%。
package proxy

import (
	"compress/gzip"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/andybalholm/brotli"
)

// minCompressSize 以下不压：省不了几个字节，反而多一层开销。
const minCompressSize = 1024

// compressibleExt 按扩展名判定「值得压缩」。
// 为什么必须看扩展名：上游把 .js 当 application/octet-stream 发（实测 ext-all.js），
// 只看 MIME 会漏掉最大的那个文件。
var compressibleExt = map[string]bool{
	".js": true, ".mjs": true, ".jsc": true, ".css": true, ".json": true,
	".map": true, ".svg": true, ".xml": true, ".txt": true, ".html": true,
	".htm": true, ".csv": true, ".wasm": true,
}

// incompressibleExt 是已经压过的格式，明确不压（避免白烧 CPU）。
var incompressibleExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".ico": true, ".bmp": true, ".woff": true, ".woff2": true, ".ttf": true,
	".otf": true, ".eot": true, ".zip": true, ".gz": true, ".rar": true,
	".7z": true, ".mp4": true, ".webm": true, ".mp3": true, ".pdf": true,
}

// responseCompressible 判断一个响应值不值得压。扩展名优先，MIME 兜底。
func responseCompressible(reqPath, contentType string) bool {
	ext := strings.ToLower(path.Ext(reqPath))
	if compressibleExt[ext] {
		return true
	}
	if incompressibleExt[ext] {
		return false
	}
	if i := strings.IndexByte(contentType, 0x3b); i >= 0 {
		contentType = contentType[:i]
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	switch {
	case strings.HasPrefix(ct, "text/event-stream"):
		return false // SSE 要逐条刷新，压了反而延迟
	case strings.HasPrefix(ct, "text/"):
		return true
	case ct == "application/json", ct == "application/javascript",
		ct == "application/xml", ct == "application/xhtml+xml",
		ct == "application/x-javascript", ct == "image/svg+xml":
		return true
	}
	return false
}

// acceptsGzip 解析 Accept-Encoding，认得 q=0（明确拒绝）。
func acceptsGzip(r *http.Request) bool { return acceptsEncoding(r, "gzip") }

// addVary 保证 Vary 里只有一份 Accept-Encoding。
func addVary(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for _, item := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(item), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}

// compressWriter 在写响应头时决定用哪种压缩。包在 ServeHTTP 的 ResponseWriter 上，
// 由 httputil.ReverseProxy 通过 ResponseController（Unwrap）找到 Flush。
type compressWriter struct {
	http.ResponseWriter
	req         *http.Request
	brEnabled   bool           // 配置是否允许 brotli（COMPRESS_BROTLI）
	enc         string         // ""=不压，gzip / br
	zw          io.WriteCloser // 懒创建
	wroteHeader bool
}

func newCompressWriter(w http.ResponseWriter, r *http.Request, brEnabled bool) *compressWriter {
	return &compressWriter{ResponseWriter: w, req: r, brEnabled: brEnabled}
}

// Unwrap 让 http.ResponseController 找到底层的 Flush/Hijack。
func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *compressWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	if enc := w.chooseEncoding(code); enc != "" {
		h := w.Header()
		h.Del("Content-Length") // 压完长度变了，交给 chunked
		h.Set("Content-Encoding", enc)
		addVary(h, "Accept-Encoding")
		w.enc = enc
	}
	w.ResponseWriter.WriteHeader(code)
}

// chooseEncoding 决定这次响应用哪种编码；返回 "" 表示不压。
func (w *compressWriter) chooseEncoding(code int) string {
	if code != http.StatusOK || w.req.Method == http.MethodHead {
		return ""
	}
	if w.req.Header.Get("Range") != "" || w.req.Header.Get("Upgrade") != "" {
		return ""
	}
	h := w.Header()
	if h.Get("Content-Encoding") != "" || h.Get("Content-Range") != "" {
		return ""
	}
	if n, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64); err == nil && n < minCompressSize {
		return ""
	}
	if !responseCompressible(w.req.URL.Path, h.Get("Content-Type")) {
		return ""
	}
	if w.brEnabled && acceptsBrotli(w.req) {
		return "br"
	}
	if acceptsGzip(w.req) {
		return "gzip"
	}
	return ""
}

func (w *compressWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.enc == "" {
		return w.ResponseWriter.Write(p)
	}
	if w.zw == nil {
		if w.enc == "br" {
			w.zw = brotli.NewWriterLevel(w.ResponseWriter, brotliQuality)
		} else {
			w.zw = gzip.NewWriter(w.ResponseWriter)
		}
	}
	return w.zw.Write(p)
}

// Flush 逐块刷出去：反代 FlushInterval=-1，SSE/大文件导出不能被攒住。
func (w *compressWriter) Flush() {
	if f, ok := w.zw.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Close 写压缩结束标记；ReverseProxy 不会替我们关。
func (w *compressWriter) Close() error {
	if w.zw != nil {
		return w.zw.Close()
	}
	return nil
}

// compressForClient 给缓存命中的响应挑一种编码（br 优先），返回压缩后的字节与编码名；
// 不值得压或压缩失败时返回 nil，调用方原样发送。
func compressForClient(r *http.Request, body []byte, contentType, reqPath string, brEnabled bool) ([]byte, string) {
	if !responseCompressible(reqPath, contentType) {
		return nil, ""
	}
	if brEnabled && acceptsBrotli(r) {
		if b, err := brotliBytes(body); err == nil {
			return b, "br"
		}
	}
	if acceptsGzip(r) {
		if b, err := gzipBytes(body); err == nil {
			return b, "gzip"
		}
	}
	return nil, ""
}
