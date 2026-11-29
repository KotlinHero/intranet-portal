//go:build windows

package agentapi

import "os"

// chownLike 在 Windows 上是空操作（本地跑 go test 用；线上 portal 永远跑在 Linux 容器里）。
func chownLike(path string, dir os.FileInfo) error { return nil }
