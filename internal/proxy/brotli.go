// brotli 压缩：隧道带宽是真正的瓶颈，而 brotli 在 JS/CSS 上通常比 gzip 再小 15–20%。
//
// 只对「门户自己压」的响应生效：上游已经压过的（gzip/br）原样透传，不重复压。
// 用 COMPRESS_BROTLI=0 可以一键退回「只发 gzip」的旧行为。
package proxy

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"

	"github.com/andybalholm/brotli"
)

// brotliQuality 取 5（范围 0–11）：默认 11 在几百 KB 的包上要几百毫秒，
// 对反代不划算；5 已经能拿到大部分收益，CPU 大约是 gzip 的两倍以内。
const brotliQuality = 5

// acceptsEncoding 判断客户端是否接受某个编码（认得 q=0 的明确拒绝）。
func acceptsEncoding(r *http.Request, name string) bool {
	for _, v := range r.Header.Values("Accept-Encoding") {
		for _, part := range strings.Split(v, ",") {
			fields := strings.Split(part, ";")
			if !strings.EqualFold(strings.TrimSpace(fields[0]), name) {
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

// acceptsBrotli 判断客户端是否接受 br。
func acceptsBrotli(r *http.Request) bool { return acceptsEncoding(r, "br") }

// brotliBytes 用固定档位压一份字节。
func brotliBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := brotli.NewWriterLevel(&buf, brotliQuality)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
