package sites

import "testing"

func TestValidateTarget(t *testing.T) {
	valid := []string{
		"192.168.1.10:8080",
		"10.1.2.3:80",
		"172.16.5.4:8080",
		"100.64.1.1:8080",
		"chis-server:8083",
		"intranet.example.local:443",
		"[fd00::1]:8080",
	}
	for _, v := range valid {
		if err := ValidateTarget(v); err != nil {
			t.Errorf("应该接受 %q: %v", v, err)
		}
	}

	invalid := map[string]string{
		"127.0.0.1:8080":      "回环",
		"localhost:8080":      "localhost",
		"169.254.169.254:80":  "云元数据",
		"8.8.8.8:53":          "公网",
		"1.1.1.1:443":         "公网",
		"0.0.0.0:80":          "未指定",
		"192.168.1.10":       "缺端口",
		"192.168.1.10:0":     "端口 0",
		"192.168.1.10:99999": "端口越界",
		"[::1]:8080":          "IPv6 回环",
	}
	for v, why := range invalid {
		if err := ValidateTarget(v); err == nil {
			t.Errorf("应该拒绝 %q（%s）", v, why)
		}
	}
}
