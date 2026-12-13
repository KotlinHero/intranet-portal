// 内容哈希 URL：资源名或版本参数里带着构建哈希，内容一变 URL 就变。
// 这类资源可以给很长的缓存时间——不必每隔 STATIC_CACHE_TTL 就回隧道重下几百 KB。
//
// 判定故意保守：只认「命名里的哈希」和「v/ver/version 这类版本参数里至少 6 位的值」，
// 避免把 ?id=3 这种业务参数当成版本号，把动态内容缓存成一天。
package proxy

import (
	"net/url"
	"regexp"
	"strings"
)

// manage.09b73bed908771576424.js / app.1a2b3c4d.css / logo.3f2a1b0c9d8e.png
var hashedNameRe = regexp.MustCompile(`\.[0-9a-f]{8,64}\.(?:js|mjs|css|png|jpe?g|gif|webp|svg|woff2?|ttf|otf|eot|ico)$`)

// 常见的版本查询参数名。
var versionParams = map[string]bool{
	"v": true, "ver": true, "version": true, "rev": true, "hash": true,
}

// 版本值至少 6 位、只含 URL 里常见的字符；?v=1 / ?v=2 这种计数器不算哈希。
var versionValueRe = regexp.MustCompile(`^[0-9A-Za-z._-]{6,64}$`)

// immutableURL 判断这个请求是否指向「内容不可变」的静态资源。
// 调用方只对静态资源（.js/.css/图片/字体）用它，HTML 不走这条路。
func immutableURL(urlPath, rawQuery string) bool {
	if hashedNameRe.MatchString(strings.ToLower(urlPath)) {
		return true
	}
	if rawQuery == "" {
		return false
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return false
	}
	for k, vs := range q {
		if !versionParams[strings.ToLower(k)] {
			continue
		}
		for _, v := range vs {
			if versionValueRe.MatchString(v) {
				return true
			}
		}
	}
	return false
}
