// 响应压缩：隧道带宽是真正的瓶颈。
//
// 站点机的上行（实测 30–70 KB/s）比 RTT 贵得多：717 KB 的 ext-all.js 要传十几秒。
// 上游 Tomcat 只按 MIME 压缩，而这个文件是以 application/octet-stream 发出来的，
// 于是门户把 717 KB 原样推到浏览器。这里在门户侧按扩展名兜底 gzip。
package proxy

import (
	"compress/gzip"
	"net/http"
	"path"
	"strconv"
	"strings"
)

// minCompressSize 以下不压：省不了几个字节，反而多一层开销。
const minCompressSize = 1024

// compressibleExt 按扩展名判定"值得压缩"。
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
	if i := strings.IndexByte(contentType, ';'); i >= 0 {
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
func acceptsGzip(r *http.Request) bool {
	for _, v := range r.Header.Values("Accept-Encoding") {
		for _, part := range strings.Split(v, ",") {
			fields := strings.Split(part, ";")
			if !strings.EqualFold(strings.TrimSpace(fields[0]), "gzip") {
				continue
			}
			q := 1.0
			for _, param := range fields[1:] {
				param = strings.TrimSpace(param)
				if strings.HasPrefix(param, "q=") {
					if f, err := strconv.ParseFloat(strings.TrimPrefix(param, "q="), 64); err == nil {
						q = f
					}
				}
			}
			if q > 0 {
				return true
			}
		}
	}
	return false
}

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

// compressWriter 在写响应头时决定是否 gzip。包在 ServeHTTP 的 ResponseWriter 上，
// 由 httputil.ReverseProxy 通过 ResponseController（Unwrap）找到 Flush。
type compressWriter struct {
	http.ResponseWriter
	req         *http.Request
	gz          *gzip.Writer
	wroteHeader bool
	compressing bool
}

func newCompressWriter(w http.ResponseWriter, r *http.Request) *compressWriter {
	return &compressWriter{ResponseWriter: w, req: r}
}

// Unwrap 让 http.ResponseController 找到底层的 Flush/Hijack。
func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *compressWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	if w.shouldCompress(code) {
		h := w.Header()
		h.Del("Content-Length") // 压完长度变了，交给 chunked
		h.Set("Content-Encoding", "gzip")
		addVary(h, "Accept-Encoding")
		w.compressing = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *compressWriter) shouldCompress(code int) bool {
	if code != http.StatusOK || w.req.Method == http.MethodHead {
		return false
	}
	if w.req.Header.Get("Range") != "" || w.req.Header.Get("Upgrade") != "" {
		return false
	}
	if !acceptsGzip(w.req) {
		return false
	}
	h := w.Header()
	if h.Get("Content-Encoding") != "" || h.Get("Content-Range") != "" {
		return false
	}
	if n, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64); err == nil && n < minCompressSize {
		return false
	}
	return responseCompressible(w.req.URL.Path, h.Get("Content-Type"))
}

func (w *compressWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if !w.compressing {
		return w.ResponseWriter.Write(p)
	}
	if w.gz == nil {
		w.gz = gzip.NewWriter(w.ResponseWriter)
	}
	return w.gz.Write(p)
}

// Flush 逐块刷出去：反代 FlushInterval=-1，SSE/大文件导出不能被攒住。
func (w *compressWriter) Flush() {
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Close 写 gzip 结束标记；ReverseProxy 不会替我们关。
func (w *compressWriter) Close() error {
	if w.gz != nil {
		return w.gz.Close()
	}
	return nil
}
