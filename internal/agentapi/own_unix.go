//go:build !windows

package agentapi

import (
	"os"
	"syscall"
)

// chownLike 把 path 的属主/属组设成 dir 的属主/属组。
// 目的：容器以 root 写文件，而宿主机上的 sshd 是以 tunnel 身份读 authorized_keys 的。
func chownLike(path string, dir os.FileInfo) error {
	st, ok := dir.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return os.Chown(path, int(st.Uid), int(st.Gid))
}
