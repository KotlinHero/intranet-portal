package agentapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/agentdist"
	"github.com/KotlinHero/intranet-portal/internal/agents"
	"github.com/KotlinHero/intranet-portal/internal/agentupdate"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

const testToken = "agent-token"

type env struct {
	srv      *httptest.Server
	store    *sites.Store
	registry *agents.Registry
	notifier *Notifier
	keysPath string
	ctrl     *Controller
}

func newEnv(t *testing.T, keysPath string) *env {
	t.Helper()
	dir := t.TempDir()

	store, err := sites.Open(filepath.Join(dir, "sites.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := agents.Open(filepath.Join(dir, "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	notify := NewNotifier()
	ctl := New(Config{
		Token:              testToken,
		Uplink:             Uplink{User: "tunnel", Host: "203.0.113.10", Port: 22},
		AuthorizedKeysPath: keysPath,
		LongPollMax:        2 * time.Second,
	}, store, reg, notify, slog.Default())

	mux := http.NewServeMux()
	ctl.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return &env{srv: srv, store: store, registry: reg, notifier: notify, keysPath: keysPath, ctrl: ctl}
}

func (e *env) get(t *testing.T, path, token string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
	if token != "" {
		req.Header.Set(HeaderToken, token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func (e *env) post(t *testing.T, path, body, token string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set(HeaderToken, token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func TestGuard(t *testing.T) {
	e := newEnv(t, "")
	if res, _ := e.get(t, "/api/agent/desired", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401，得到 %d", res.StatusCode)
	}

	// 未配置 token → 503
	ctl := New(Config{}, e.store, e.registry, e.notifier, slog.Default())
	mux := http.NewServeMux()
	ctl.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	res, err := http.Get(srv.URL + "/api/agent/desired")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("未配置 AGENT_TOKEN 应 503，得到 %d", res.StatusCode)
	}
}

func TestDesiredOnlyReturnsEnabledSites(t *testing.T) {
	e := newEnv(t, "")
	_, err := e.store.Mutate(func(cur []sites.Site) ([]sites.Site, error) {
		return append(cur,
			sites.Site{Slug: "demo", Name: "卫生", Target: "192.168.1.10:8080", LocalPort: 20000, Enabled: true},
			sites.Site{Slug: "oa", Name: "OA", Target: "10.0.0.5:80", LocalPort: 20001, Enabled: false},
		), nil
	})
	if err != nil {
		t.Fatal(err)
	}

	_, body := e.get(t, "/api/agent/desired?revision=1", testToken)
	sitesOut := body["sites"].([]any)
	if len(sitesOut) != 1 {
		t.Fatalf("只应下发启用的站点，得到 %d: %v", len(sitesOut), sitesOut)
	}
	first := sitesOut[0].(map[string]any)
	if first["slug"] != "demo" || first["target"] != "192.168.1.10:8080" || first["localPort"].(float64) != 20000 {
		t.Fatalf("下发内容不符: %v", first)
	}
	uplink := body["uplink"].(map[string]any)
	if uplink["host"] != "203.0.113.10" || uplink["user"] != "tunnel" {
		t.Fatalf("uplink 不符: %v", uplink)
	}
}

func TestDesiredLongPollWakesOnChange(t *testing.T) {
	e := newEnv(t, "")
	if _, err := e.store.Mutate(func(cur []sites.Site) ([]sites.Site, error) {
		return append(cur, sites.Site{Slug: "base", Name: "base", Target: "10.0.0.9:80", LocalPort: 20009, Enabled: true}), nil
	}); err != nil {
		t.Fatal(err)
	}
	rev := e.store.Revision()

	done := make(chan int64, 1)
	go func() {
		// 带上当前 revision：客户端已同步过，服务端应挂起等待变更
		url := "/api/agent/desired?revision=" + itoa(rev) + "&wait=2s"
		_, body := e.get(t, url, testToken)
		done <- int64(body["revision"].(float64))
	}()

	time.Sleep(100 * time.Millisecond)
	if _, err := e.store.Mutate(func(cur []sites.Site) ([]sites.Site, error) {
		return append(cur, sites.Site{Slug: "oa", Name: "OA", Target: "10.0.0.5:80", LocalPort: 20000, Enabled: true}), nil
	}); err != nil {
		t.Fatal(err)
	}
	e.notifier.Bump()

	select {
	case got := <-done:
		if got == rev {
			t.Fatalf("revision 应已变化")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("长轮询没有被变更唤醒")
	}
}

func TestDesiredLongPollTimesOut(t *testing.T) {
	e := newEnv(t, "")
	if _, err := e.store.Mutate(func(cur []sites.Site) ([]sites.Site, error) {
		return append(cur, sites.Site{Slug: "base", Name: "base", Target: "10.0.0.9:80", LocalPort: 20009, Enabled: true}), nil
	}); err != nil {
		t.Fatal(err)
	}
	rev := e.store.Revision()

	start := time.Now()
	_, body := e.get(t, "/api/agent/desired?revision="+itoa(rev)+"&wait=300ms", testToken)
	if time.Since(start) < 250*time.Millisecond {
		t.Fatalf("应等待接近 wait 时长，实际 %v", time.Since(start))
	}
	if int64(body["revision"].(float64)) != rev {
		t.Fatalf("超时也应返回当前 revision %d，得到 %v", rev, body["revision"])
	}
}

func TestStatusRecorded(t *testing.T) {
	e := newEnv(t, "")
	res, _ := e.post(t, "/api/agent/status",
		`{"agentId":"3f9c21ab","agentVersion":"0.2.0","sshOk":true,"sites":[{"slug":"demo","state":"running"}]}`,
		testToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态上报应 200，得到 %d", res.StatusCode)
	}
	s, ok := e.registry.StatusOf("3f9c21ab")
	if !ok || !s.SSHOK || len(s.Sites) != 1 || s.Sites[0].Slug != "demo" {
		t.Fatalf("状态未记录: %+v", s)
	}
}

func TestRegisterWritesManagedBlockAndKeepsManualKeys(t *testing.T) {
	keysPath := filepath.Join(t.TempDir(), "authorized_keys")
	manual := "ssh-ed25519 MANUALKEY ops@laptop\n"
	if err := os.WriteFile(keysPath, []byte(manual), 0o600); err != nil {
		t.Fatal(err)
	}

	e := newEnv(t, keysPath)
	res, _ := e.post(t, "/api/agent/register",
		`{"agentId":"3f9c21ab","label":"W7-CHIS","fingerprint":"fp-1","publicKey":"ssh-ed25519 AAAAKEY agent"}`,
		testToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("登记应 200，得到 %d", res.StatusCode)
	}

	b, err := os.ReadFile(keysPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if !strings.Contains(got, "MANUALKEY") {
		t.Fatalf("手工密钥被冲掉了:\n%s", got)
	}
	if !strings.Contains(got, `restrict,port-forwarding,command="/bin/false" ssh-ed25519 AAAAKEY agent`) {
		t.Fatalf("托管行格式不对:\n%s", got)
	}
	if !strings.Contains(got, "intranet-agent:3f9c21ab") {
		t.Fatalf("托管行缺少 agent 标识:\n%s", got)
	}

	// 再登记一次不应重复插入
	if _, _ = e.post(t, "/api/agent/register",
		`{"agentId":"3f9c21ab","label":"W7-CHIS","fingerprint":"fp-1","publicKey":"ssh-ed25519 AAAAKEY agent"}`,
		testToken); true {
		b2, _ := os.ReadFile(keysPath)
		if n := strings.Count(string(b2), "AAAAKEY"); n != 1 {
			t.Fatalf("重复登记应幂等，AAAAKEY 出现 %d 次:\n%s", n, b2)
		}
		if strings.Count(string(b2), "BEGIN intranet-portal managed") != 1 {
			t.Fatalf("托管段应只有一份:\n%s", b2)
		}
	}

	if runtime.GOOS != "windows" { // Windows 上 os.Chmod 只映射只读位
		fi, err := os.Stat(keysPath)
		if err != nil {
			t.Fatal(err)
		}
		// 0644：文件里只有公钥；宿主机 sshd 以 tunnel 身份读，root:root 0600 会被拒。
		// 注意不是 0666/0664 —— StrictModes 要求组/其他人不可写。
		if perm := fi.Mode().Perm(); perm != 0o644 {
			t.Fatalf("authorized_keys 权限应为 0644，实际 %v", fi.Mode())
		}
	}
}

func TestRegisterRejectsBadKeyAndConflict(t *testing.T) {
	e := newEnv(t, filepath.Join(t.TempDir(), "authorized_keys"))

	res, _ := e.post(t, "/api/agent/register", `{"agentId":"a1","publicKey":"not-a-key"}`, testToken)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法公钥应 400，得到 %d", res.StatusCode)
	}
	res, _ = e.post(t, "/api/agent/register", `{"agentId":"a1","publicKey":"ssh-ed25519 A\nsecond line"}`, testToken)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("多行公钥应 400，得到 %d", res.StatusCode)
	}

	if res, _ = e.post(t, "/api/agent/register",
		`{"agentId":"a1","fingerprint":"fp-1","publicKey":"ssh-ed25519 KEY1 x"}`, testToken); res.StatusCode != http.StatusOK {
		t.Fatalf("首次登记应 200，得到 %d", res.StatusCode)
	}
	if res, _ = e.post(t, "/api/agent/register",
		`{"agentId":"a1","fingerprint":"fp-2","publicKey":"ssh-ed25519 KEY2 x"}`, testToken); res.StatusCode != http.StatusConflict {
		t.Fatalf("同 ID 不同指纹应 409，得到 %d", res.StatusCode)
	}
}

func TestDesiredWithoutUplinkIsServerError(t *testing.T) {
	e := newEnv(t, "")
	e.ctrl.cfg.Uplink = Uplink{}
	res, body := e.get(t, "/api/agent/desired", testToken)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("未配置上行目标应 500，得到 %d", res.StatusCode)
	}
	if !strings.Contains(body["error"].(string), "UPLINK_HOST") {
		t.Fatalf("错误信息应提示配置项: %v", body["error"])
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func TestManifestAndBinary(t *testing.T) {
	distDir := t.TempDir()
	payload := []byte("FAKE-AGENT-BINARY-0123456789")
	if err := os.WriteFile(filepath.Join(distDir, agentdist.Filename("0.3.1", "amd64")), payload, 0o644); err != nil {
		t.Fatal(err)
	}

	e := newEnv(t, "")
	e.ctrl.cfg.Dist = agentdist.New(distDir)
	e.ctrl.cfg.UpdateMode = "auto"

	res, body := e.get(t, "/api/agent/v1/manifest?arch=amd64", testToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("manifest 应 200，得到 %d", res.StatusCode)
	}
	if body["version"] != "0.3.1" || int64(body["size"].(float64)) != int64(len(payload)) {
		t.Fatalf("manifest 内容不符: %v", body)
	}
	sum, ok := agentdist.New(distDir).Latest("amd64")
	if !ok {
		t.Fatal("应能读到产物")
	}
	if !strings.EqualFold(body["sha256"].(string), sum.SHA256) {
		t.Fatalf("sha256 不符: %v != %s", body["sha256"], sum.SHA256)
	}
}

func TestBinaryDownloadSupportsRangeAndChecksumHeader(t *testing.T) {
	distDir := t.TempDir()
	payload := []byte("0123456789abcdef")
	if err := os.WriteFile(filepath.Join(distDir, agentdist.Filename("0.4.0", "amd64")), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, "")
	e.ctrl.cfg.Dist = agentdist.New(distDir)

	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/agent/v1/binary?arch=amd64", nil)
	req.Header.Set(HeaderToken, testToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("下载应 200，得到 %d", res.StatusCode)
	}
	if res.Header.Get("X-Checksum-SHA256") == "" {
		t.Fatal("缺少 X-Checksum-SHA256 头")
	}
	got := make([]byte, len(payload))
	_, _ = res.Body.Read(got)
	if string(got) != string(payload) {
		t.Fatalf("内容不符: %q", got)
	}

	// Range 续传
	req2, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/agent/v1/binary?arch=amd64", nil)
	req2.Header.Set(HeaderToken, testToken)
	req2.Header.Set("Range", "bytes=0-3")
	res2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusPartialContent {
		t.Fatalf("Range 请求应 206，得到 %d", res2.StatusCode)
	}
	part := make([]byte, 4)
	_, _ = io.ReadFull(res2.Body, part)
	if string(part) != "0123" {
		t.Fatalf("分段内容不符: %q", part)
	}
}

func TestDesiredIncludesUpdateOnlyWhenAuto(t *testing.T) {
	distDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(distDir, agentdist.Filename("0.5.0", "amd64")), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := newEnv(t, "")
	e.ctrl.cfg.Dist = agentdist.New(distDir)

	e.ctrl.cfg.UpdateMode = "auto"
	_, body := e.get(t, "/api/agent/desired?revision=0&arch=amd64", testToken)
	agentBlock, ok := body["agent"].(map[string]any)
	if !ok {
		t.Fatalf("auto 模式应下发 agent 更新块: %v", body)
	}
	if agentBlock["targetVersion"] != "0.5.0" || agentBlock["downloadPath"] != "/api/agent/v1/binary?arch=amd64" {
		t.Fatalf("更新块内容不符: %v", agentBlock)
	}

	e.ctrl.cfg.UpdateMode = "hold"
	_, body = e.get(t, "/api/agent/desired?revision=0", testToken)
	if _, ok := body["agent"]; ok {
		t.Fatalf("hold 模式不应下发更新块: %v", body)
	}
}

func TestManifestNotFoundWhenNoBinary(t *testing.T) {
	e := newEnv(t, "")
	e.ctrl.cfg.Dist = agentdist.New(t.TempDir())
	res, _ := e.get(t, "/api/agent/v1/manifest?arch=amd64", testToken)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("没有二进制应 404，得到 %d", res.StatusCode)
	}
}

func TestDesiredIncludesUplinkHostKeys(t *testing.T) {
	e := newEnv(t, "")
	e.ctrl.cfg.Uplink.HostKeys = []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest test@a"}

	_, body := e.get(t, "/api/agent/desired?revision=0", testToken)
	uplink, ok := body["uplink"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 uplink: %v", body)
	}
	keys, ok := uplink["hostKeys"].([]any)
	if !ok || len(keys) != 1 {
		t.Fatalf("hostKeys 未下发: %v", uplink)
	}
	if keys[0] != "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest test@a" {
		t.Fatalf("hostKeys 内容不符: %v", keys)
	}
}

// sshd 以 tunnel 身份读 authorized_keys：文件必须"别人也读得到、但谁都不能写"，
// 否则 agent 侧只会看到 "unable to authenticate ... [none publickey]"。
// （属主对齐目录在 own_unix.go 里做，这里只钉住权限位，跨平台都能跑。）
func TestAuthorizedKeysIsReadableBySSHD(t *testing.T) {
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	if err := os.MkdirAll(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, "")
	e.ctrl.cfg.AuthorizedKeysPath = filepath.Join(keys, "authorized_keys")

	if err := e.ctrl.syncAuthorizedKeys(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(e.ctrl.cfg.AuthorizedKeysPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return // Windows 上 os.Chmod 只映射只读位
	}
	mode := fi.Mode().Perm()
	if mode&0o004 == 0 {
		t.Fatalf("authorized_keys 权限 %o：sshd 以 tunnel 身份读不到（这正是 SSH 认证失败的根因）", mode)
	}
	if mode&0o022 != 0 {
		t.Fatalf("authorized_keys 权限 %o：组/其他人可写，sshd StrictModes 会拒绝", mode)
	}
}

// enableUpdates 给 env 装上"手动更新"所需的依赖：请求表 + 二进制目录。
func (e *env) enableUpdates(t *testing.T) (*agentupdate.Store, string) {
	t.Helper()
	dir := t.TempDir()
	updates, err := agentupdate.Open(filepath.Join(dir, "agent_updates.json"))
	if err != nil {
		t.Fatal(err)
	}
	e.ctrl.SetUpdates(updates)
	distDir := filepath.Join(dir, "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.ctrl.cfg.Dist = agentdist.New(distDir)
	return updates, distDir
}

func writeArtifact(t *testing.T, dir, version, arch string) {
	t.Helper()
	path := filepath.Join(dir, agentdist.Filename(version, arch))
	if err := os.WriteFile(path, []byte(version+"-"+arch), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestManualUpdateForcesOnlyThatAgent(t *testing.T) {
	e := newEnv(t, "")
	updates, distDir := e.enableUpdates(t)
	writeArtifact(t, distDir, "0.9.0", "amd64")

	if _, err := e.registry.Register(agents.Agent{ID: "aaaa", PublicKey: "ssh-ed25519 A"}, "fp"); err != nil {
		t.Fatal(err)
	}
	e.registry.SetStatus(agents.Status{AgentID: "aaaa", Version: "0.4.0", Arch: "amd64", SSHOK: true})
	if err := updates.Put(agentupdate.Request{AgentID: "aaaa"}); err != nil {
		t.Fatal(err)
	}

	_, body := e.get(t, "/api/agent/desired?arch=amd64&agentId=aaaa", testToken)
	agent, ok := body["agent"].(map[string]any)
	if !ok {
		t.Fatalf("desired 没有 agent 字段: %v", body)
	}
	if agent["targetVersion"] != "0.9.0" || agent["force"] != true {
		t.Fatalf("手动更新指令不对: %v", agent)
	}
	if agent["downloadPath"] != "/api/agent/v1/binary?arch=amd64" {
		t.Fatalf("downloadPath = %v", agent["downloadPath"])
	}

	// 别的 agent 只会拿到普通的自动更新（没有 force）。
	_, other := e.get(t, "/api/agent/desired?arch=amd64&agentId=bbbb", testToken)
	otherAgent, _ := other["agent"].(map[string]any)
	if otherAgent["force"] == true {
		t.Fatalf("更新请求不该发给别的 agent: %v", otherAgent)
	}

	// 上报新版本 → 请求自动清除。
	e.post(t, "/api/agent/status",
		"{\"agentId\":\"aaaa\",\"agentVersion\":\"0.9.0\",\"arch\":\"amd64\",\"sshOk\":true}", testToken)
	if _, ok := updates.Get("aaaa"); ok {
		t.Fatal("版本追平后更新请求应被清除")
	}
}

// 旧版 agent 不带 agentId：全站只剩一台没上报架构时，用它的 arch 认领请求。
func TestDesiredAttributesSoleUnknownArchAgent(t *testing.T) {
	e := newEnv(t, "")
	updates, distDir := e.enableUpdates(t)
	writeArtifact(t, distDir, "0.9.0", "386")

	if _, err := e.registry.Register(agents.Agent{ID: "aaaa", PublicKey: "ssh-ed25519 A"}, "fp"); err != nil {
		t.Fatal(err)
	}
	if err := updates.Put(agentupdate.Request{AgentID: "aaaa"}); err != nil {
		t.Fatal(err)
	}

	_, body := e.get(t, "/api/agent/desired?arch=386", testToken)
	agent, ok := body["agent"].(map[string]any)
	if !ok || agent["force"] != true {
		t.Fatalf("应把请求认领给唯一未知架构的 agent: %v", body)
	}
	if agent["downloadPath"] != "/api/agent/v1/binary?arch=386" {
		t.Fatalf("应按 386 选包: %v", agent["downloadPath"])
	}
	if st, ok := e.registry.StatusOf("aaaa"); !ok || st.Arch != "386" {
		t.Fatalf("架构没记下来: %+v", st)
	}
}

// 两台都没上报架构时不能猜：猜错会把 386 机器刷成 amd64。
func TestDesiredDoesNotGuessWithMultipleUnknownArch(t *testing.T) {
	e := newEnv(t, "")
	updates, distDir := e.enableUpdates(t)
	writeArtifact(t, distDir, "0.9.0", "amd64")

	for _, id := range []string{"aaaa", "bbbb"} {
		if _, err := e.registry.Register(agents.Agent{ID: id, PublicKey: "ssh-ed25519 " + id}, "fp-"+id); err != nil {
			t.Fatal(err)
		}
	}
	if err := updates.Put(agentupdate.Request{AgentID: "aaaa"}); err != nil {
		t.Fatal(err)
	}

	_, body := e.get(t, "/api/agent/desired?arch=amd64", testToken)
	if agent, ok := body["agent"].(map[string]any); ok && agent["force"] == true {
		t.Fatalf("多台未知架构时不该下发手动更新: %v", agent)
	}
	for _, id := range []string{"aaaa", "bbbb"} {
		if st, _ := e.registry.StatusOf(id); st.Arch != "" {
			t.Fatalf("不该给 %s 猜架构: %+v", id, st)
		}
	}
}

func TestStatusCarriesArch(t *testing.T) {
	e := newEnv(t, "")
	e.post(t, "/api/agent/status",
		"{\"agentId\":\"aaaa\",\"agentVersion\":\"0.4.9\",\"arch\":\"386\",\"sshOk\":true}", testToken)
	st, ok := e.registry.StatusOf("aaaa")
	if !ok || st.Arch != "386" || st.Version != "0.4.9" {
		t.Fatalf("status 没带上 arch: %+v", st)
	}
}

// 下载失败时 agent 会在下一次心跳里再拿到同一条指令：必须退避 + 限次，
// 否则就是每 25 秒重下一次 8MB。
func TestManualUpdateBacksOffAndStops(t *testing.T) {
	e := newEnv(t, "")
	updates, distDir := e.enableUpdates(t)
	writeArtifact(t, distDir, "0.9.0", "amd64")

	if _, err := e.registry.Register(agents.Agent{ID: "aaaa", PublicKey: "ssh-ed25519 A"}, "fp"); err != nil {
		t.Fatal(err)
	}
	e.registry.SetStatus(agents.Status{AgentID: "aaaa", Version: "0.4.0", Arch: "amd64", SSHOK: true})
	if err := updates.Put(agentupdate.Request{AgentID: "aaaa"}); err != nil {
		t.Fatal(err)
	}

	force := func() bool {
		t.Helper()
		_, body := e.get(t, "/api/agent/desired?arch=amd64&agentId=aaaa", testToken)
		agent, _ := body["agent"].(map[string]any)
		return agent != nil && agent["force"] == true
	}

	if !force() {
		t.Fatal("第一次应下发")
	}
	if force() {
		t.Fatal("冷却期内（10 分钟）不应重复下发")
	}

	// 模拟冷却结束，连续重试到上限。
	for i := 0; i < 5; i++ {
		req, ok := updates.Get("aaaa")
		if !ok {
			t.Fatal("请求不见了")
		}
		req.SentAt = time.Now().Add(-agentupdate.RetryCooldown - time.Minute)
		if err := updates.Put(req); err != nil {
			t.Fatal(err)
		}
		_ = force()
	}
	req, _ := updates.Get("aaaa")
	if req.Attempts != agentupdate.MaxAttempts {
		t.Fatalf("Attempts = %d，期望 %d", req.Attempts, agentupdate.MaxAttempts)
	}

	req.SentAt = time.Now().Add(-agentupdate.RetryCooldown - time.Minute)
	_ = updates.Put(req)
	if force() {
		t.Fatalf("达到 %d 次上限后不该再下发", agentupdate.MaxAttempts)
	}
}
