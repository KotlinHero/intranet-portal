package sites

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ValidateTarget 校验站点目标地址：只允许内网地址。
//
// 这条约束挡的是"把门户变成内网探测器/跳板"：站点记录一旦被写入，agent 就会
// 从内网侧连它，所以不能让任何人指定 127.0.0.1、云元数据地址或任意公网地址。
func ValidateTarget(target string) error {
	host, portStr, err := SplitHostPort(target)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("端口非法: %q", portStr)
	}

	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		switch {
		case ip.IsLoopback():
			return fmt.Errorf("不允许回环地址（%s）：门户自己就在 A 上，回环意味着探测 A 本机", host)
		case ip.IsUnspecified():
			return fmt.Errorf("不允许 0.0.0.0/:")
		case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast():
			return fmt.Errorf("不允许链路本地地址（%s，含 169.254.169.254 云元数据）", host)
		case ip.IsMulticast(), ip.Equal(net.IPv4bcast):
			return fmt.Errorf("不允许组播/广播地址（%s）", host)
		case !isPrivateIP(ip):
			return fmt.Errorf("只允许内网地址（RFC1918 / CGNAT / ULA），收到 %s", host)
		}
		return nil
	}

	// 主机名：可以是内网 DNS 名（如 chis-server），但不能是本机名。
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return fmt.Errorf("不允许 localhost")
	}
	if strings.TrimSpace(lower) == "" {
		return fmt.Errorf("主机名为空")
	}
	return nil
}

func isPrivateIP(ip net.IP) bool {
	for _, block := range privateBlocks {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

var privateBlocks = func() []*net.IPNet {
	cidrs := []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"100.64.0.0/10", // CGNAT
		"fc00::/7",      // IPv6 ULA
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}()
