// 站点级 CSP：老系统把内网服务器写成绝对 URL（图片、同步脚本、SignalR 协商地址），
// 门户只改写 Location、正文原样交出去，于是浏览器直连内网地址 —— 不在那个网段时
// 会一直等到 TCP 超时（实测 20 秒级），`load` 被按住、标签页一直转圈；如果挂在
// 同步 <script> 上，连解析都被阻塞，整页白屏。
//
// 由页面自己声明一条 CSP 让浏览器在发请求前就拦下，是最便宜的断法：不用改上游、
// 不用动正文，也不用把那些内网服务接进门户。
package proxy

import (
	"net/http"
	"strings"
)

// applySiteCSP 给站点的 HTML 响应追加一条 CSP。
//
// 用 Add 而不是 Set：多条 CSP 是取交集，上游自己下发的策略不会被冲掉。
// 只作用 text/html：JS/CSS/图片不受影响，也不会把下载类响应搞坏。
func applySiteCSP(res *http.Response, policy string) {
	if policy == "" || res == nil || res.StatusCode != http.StatusOK {
		return
	}
	if !isHTMLContentType(res.Header.Get("Content-Type")) {
		return
	}
	res.Header.Add("Content-Security-Policy", policy)
}

// isHTMLContentType 判断响应是不是 HTML 文档（忽略 charset 等参数）。
func isHTMLContentType(ct string) bool {
	if i := strings.IndexByte(ct, 0x3b); i >= 0 {
		ct = ct[:i]
	}
	return strings.EqualFold(strings.TrimSpace(ct), "text/html")
}
