package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/agentdist"
	"github.com/KotlinHero/intranet-portal/internal/agents"
	"github.com/KotlinHero/intranet-portal/internal/agentupdate"
	"github.com/KotlinHero/intranet-portal/internal/audit"
	"github.com/KotlinHero/intranet-portal/internal/config"
	"github.com/KotlinHero/intranet-portal/internal/probe"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

func newUI(t *testing.T, dist *agentdist.Store, reg *agents.Registry, token string) http.Handler {
	t.Helper()
	h, _, _ := newUIWithUpdates(t, dist, reg, token)
	return h
}

func newUIWithUpdates(t *testing.T, dist *agentdist.Store, reg *agents.Registry, token string) (http.Handler, *agentupdate.Store, *audit.Log) {
	t.Helper()
	cfg := &config.Config{
		PortalHost:   "intranet.example.com",
		BaseDomain:   "example.com",
		PublicScheme: "https",
		Version:      "0.1.0",
	}
	dir := t.TempDir()
	store, err := sites.Open(filepath.Join(dir, "sites.json"))
	if err != nil {
		t.Fatal(err)
	}
	updates, err := agentupdate.Open(filepath.Join(dir, "agent_updates.json"))
	if err != nil {
		t.Fatal(err)
	}
	al, err := audit.Open(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	return Handler(cfg, store, probe.New(time.Second, time.Second), Options{
		Dist: dist, Agents: reg, AgentToken: token, Updates: updates, Audit: al,
	}, nil), updates, al
}

func postUpdate(t *testing.T, h http.Handler, values url.Values, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "https://intranet.example.com/agent/update", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func newRegistry(t *testing.T) *agents.Registry {
	t.Helper()
	reg, err := agents.Open(filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func seedDist(t *testing.T, entries map[string][]byte) *agentdist.Store {
	t.Helper()
	dir := t.TempDir()
	for name, body := range entries {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return agentdist.New(dir)
}

func get(h http.Handler, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "https://intranet.example.com"+target, nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestAgentPageListsArtifactsAndToken(t *testing.T) {
	dist := seedDist(t, map[string][]byte{
		agentdist.Filename("0.3.1", "amd64"): []byte("amd64-bytes"),
		agentdist.Filename("0.4.0", "386"):   []byte("386-bytes"),
	})
	h := newUI(t, dist, nil, "secret-token-123")

	rr := get(h, "/agent")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /agent = %d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{
		"下载安装包", "0.4.0", "0.3.1", "386", "amd64",
		"/agent/download?arch=386", "/agent/download?arch=amd64",
		"secret-token-123", "拿不准就选",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("页面缺少 %q", want)
		}
	}
	// 32 位要排在 64 位前面（老机器优先）
	if strings.Index(body, "arch=386") > strings.Index(body, "arch=amd64") {
		t.Error("386 应该排在 amd64 之前")
	}
	if !strings.Contains(rr.Header().Get("Cache-Control"), "no-store") {
		t.Errorf("下载页不应被缓存: %q", rr.Header().Get("Cache-Control"))
	}
}

func TestAgentPageHidesTokenWhenUnset(t *testing.T) {
	dist := seedDist(t, map[string][]byte{agentdist.Filename("0.4.0", "amd64"): []byte("x")})
	rr := get(newUI(t, dist, nil, ""), "/agent")
	if strings.Contains(rr.Body.String(), "显示安装令牌") {
		t.Error("没配 AGENT_TOKEN 时不应展示令牌区块")
	}
}

func TestAgentPageWithoutBinaries(t *testing.T) {
	rr := get(newUI(t, agentdist.New(t.TempDir()), nil, ""), "/agent")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /agent = %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "还没有发布 agent 二进制") {
		t.Error("空目录应提示先发布二进制")
	}
}

func TestAgentDownloadServesBinary(t *testing.T) {
	payload := []byte("PE\x00\x00binary")
	dist := seedDist(t, map[string][]byte{agentdist.Filename("0.4.0", "386"): payload})
	h := newUI(t, dist, nil, "")

	rr := get(h, "/agent/download?arch=386")
	if rr.Code != http.StatusOK {
		t.Fatalf("下载 = %d", rr.Code)
	}
	if got := rr.Body.Bytes(); string(got) != string(payload) {
		t.Fatalf("内容不符: %q", got)
	}
	if rr.Header().Get("X-Checksum-SHA256") == "" {
		t.Error("缺少 X-Checksum-SHA256")
	}
	if cd := rr.Header().Get("Content-Disposition"); !strings.Contains(cd, agentdist.Filename("0.4.0", "386")) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if rr.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("下载不应被缓存: %q", rr.Header().Get("Cache-Control"))
	}
}

func TestAgentDownloadUnknownArchFallsBackToAmd64(t *testing.T) {
	dist := seedDist(t, map[string][]byte{agentdist.Filename("0.4.0", "amd64"): []byte("amd")})
	rr := get(newUI(t, dist, nil, ""), "/agent/download?arch=mips")
	if rr.Code != http.StatusOK {
		t.Fatalf("未知架构应回落到 amd64，得到 %d", rr.Code)
	}
	if rr.Body.String() != "amd" {
		t.Fatalf("内容 = %q", rr.Body.String())
	}
}

func TestAgentDownloadMissingArch(t *testing.T) {
	dist := seedDist(t, map[string][]byte{agentdist.Filename("0.4.0", "386"): []byte("x")})
	if rr := get(newUI(t, dist, nil, ""), "/agent/download?arch=amd64"); rr.Code != http.StatusNotFound {
		t.Fatalf("没有该架构应 404，得到 %d", rr.Code)
	}
}

func TestAgentDownloadWithoutDist(t *testing.T) {
	if rr := get(newUI(t, nil, nil, ""), "/agent/download?arch=amd64"); rr.Code != http.StatusNotFound {
		t.Fatalf("未配置二进制目录应 404，得到 %d", rr.Code)
	}
}

func TestAgentsAPIListsOnlineAndOffline(t *testing.T) {
	reg := newRegistry(t)
	if _, err := reg.Register(agents.Agent{ID: "aaaaaaaa", Label: "B-PC", PublicKey: "ssh-ed25519 AAA"}, "fp"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Register(agents.Agent{ID: "bbbbbbbb", Label: "old-pc", PublicKey: "ssh-ed25519 BBB"}, "fp2"); err != nil {
		t.Fatal(err)
	}
	// 只有 aaaaaaaa 有心跳
	reg.SetStatus(agents.Status{
		AgentID: "aaaaaaaa", Version: "0.4.0", SSHOK: true, Remote: "203.0.113.9",
		Sites: []agents.SiteStatus{{Slug: "demo", State: "running"}},
	})

	rr := get(newUI(t, nil, reg, ""), "/api/agents")
	if rr.Code != http.StatusOK {
		t.Fatalf("/api/agents = %d", rr.Code)
	}
	var body struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析 JSON 失败: %v\n%s", err, rr.Body.String())
	}
	if len(body.Agents) != 2 {
		t.Fatalf("应列出 2 台 agent，得到 %d: %v", len(body.Agents), body.Agents)
	}

	byID := map[string]map[string]any{}
	for _, a := range body.Agents {
		byID[a["agentId"].(string)] = a
	}
	online, ok := byID["aaaaaaaa"]
	if !ok {
		t.Fatal("缺少 aaaaaaaa")
	}
	if online["online"] != true || online["version"] != "0.4.0" || online["sshOk"] != true {
		t.Errorf("在线状态不对: %v", online)
	}
	if sites, ok := online["sites"].([]any); !ok || len(sites) != 1 {
		t.Errorf("隧道状态未透出: %v", online["sites"])
	}

	offline, ok := byID["bbbbbbbb"]
	if !ok {
		t.Fatal("缺少 bbbbbbbb")
	}
	if offline["online"] != false {
		t.Errorf("从未心跳的 agent 应离线: %v", offline)
	}
	if _, has := offline["lastSeen"]; has {
		t.Errorf("从未心跳不应有 lastSeen: %v", offline)
	}
}

func TestAgentPageShowsRegisteredAgents(t *testing.T) {
	reg := newRegistry(t)
	if _, err := reg.Register(agents.Agent{ID: "a1b2c3d4", Label: "B-PC"}, "fp"); err != nil {
		t.Fatal(err)
	}
	reg.SetStatus(agents.Status{AgentID: "a1b2c3d4", Version: "0.4.0", SSHOK: true})

	body := get(newUI(t, nil, reg, ""), "/agent").Body.String()
	for _, want := range []string{"a1b2c3d4", "B-PC", "0.4.0", "在线"} {
		if !strings.Contains(body, want) {
			t.Errorf("页面缺少 %q", want)
		}
	}
}

func TestHumanSizeAndAgo(t *testing.T) {
	if got := humanSize(9 << 20); got != "9.0 MB" {
		t.Errorf("humanSize = %q", got)
	}
	if got := humanSize(512 << 10); got != "512 KB" {
		t.Errorf("humanSize = %q", got)
	}
	cases := []struct {
		d    time.Duration
		want string
	}{
		{5 * time.Second, "5 秒前"},
		{3 * time.Minute, "3 分钟前"},
		{5 * time.Hour, "5 小时前"},
		{72 * time.Hour, "3 天前"},
	}
	for _, c := range cases {
		if got := humanAgo(c.d); got != c.want {
			t.Errorf("humanAgo(%v) = %q，期望 %q", c.d, got, c.want)
		}
	}
}

// 探活只能报"端口未监听"；真正的原因（SSH 认证失败等）来自 agent 上报，
// 必须透到 /api/sites，否则用户在网页上只能看到一个笼统的红点。
func TestSitesCarriesAgentReportedState(t *testing.T) {
	dir := t.TempDir()
	store, err := sites.Open(filepath.Join(dir, "sites.json"), 20000, 29999)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save([]sites.Site{{
		Slug: "gwxt", Name: "内网系统", Target: "192.168.2.122:8081",
		EntryPath: "/lsehr/index.html", LocalPort: 20000, Enabled: true,
	}}); err != nil {
		t.Fatal(err)
	}

	reg, err := agents.Open(filepath.Join(dir, "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg.SetStatus(agents.Status{
		AgentID: "aaaaaaaa", Version: "0.4.9", SSHOK: false,
		Sites: []agents.SiteStatus{{
			Slug: "gwxt", State: "degraded",
			LastError: "SSH 握手/认证失败: ssh: unable to authenticate",
		}},
	})

	cfg := &config.Config{
		PortalHost: "intranet.example.com", BaseDomain: "example.com",
		PublicScheme: "https", Version: "test",
	}
	h := Handler(cfg, store, probe.New(time.Second, time.Second),
		Options{Agents: reg}, nil)

	rr := get(h, "/api/sites")
	if rr.Code != http.StatusOK {
		t.Fatalf("/api/sites = %d", rr.Code)
	}
	var body struct {
		Sites []struct {
			Slug       string `json:"slug"`
			AgentState string `json:"agentState"`
			AgentError string `json:"agentError"`
		} `json:"sites"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析失败: %v\n%s", err, rr.Body.String())
	}
	if len(body.Sites) != 1 {
		t.Fatalf("应返回 1 条，得到 %d", len(body.Sites))
	}
	got := body.Sites[0]
	if got.AgentState != "degraded" {
		t.Errorf("agentState = %q", got.AgentState)
	}
	if !strings.Contains(got.AgentError, "unable to authenticate") {
		t.Errorf("agentError = %q", got.AgentError)
	}
}
func seedAgentWithVersion(t *testing.T, reg *agents.Registry, id, version, arch string) {
	t.Helper()
	if _, err := reg.Register(agents.Agent{ID: id, Label: "B-PC", PublicKey: "ssh-ed25519 " + id}, "fp-"+id); err != nil {
		t.Fatal(err)
	}
	reg.SetStatus(agents.Status{AgentID: id, Version: version, Arch: arch, SSHOK: true})
}

func TestAgentPageShowsUpdateButtonForOutdatedAgent(t *testing.T) {
	reg := newRegistry(t)
	seedAgentWithVersion(t, reg, "a1b2c3d4", "0.4.0", "amd64")
	dist := seedDist(t, map[string][]byte{
		agentdist.Filename("0.4.9", "amd64"): []byte("amd64-bin"),
		agentdist.Filename("0.4.9", "386"):   []byte("386-bin"),
	})
	h, _, _ := newUIWithUpdates(t, dist, reg, "")

	body := get(h, "/agent").Body.String()
	for _, want := range []string{"0.4.9", "可更新", "立即更新", `name="agentId" value="a1b2c3d4"`} {
		if !strings.Contains(body, want) {
			t.Errorf("页面缺少 %q", want)
		}
	}
}

func TestAgentPageHidesUpdateButtonWhenUpToDate(t *testing.T) {
	reg := newRegistry(t)
	seedAgentWithVersion(t, reg, "a1b2c3d4", "0.4.9", "amd64")
	dist := seedDist(t, map[string][]byte{agentdist.Filename("0.4.9", "amd64"): []byte("x")})
	h, _, _ := newUIWithUpdates(t, dist, reg, "")

	body := get(h, "/agent").Body.String()
	if !strings.Contains(body, "最新") {
		t.Error("应显示“最新”")
	}
	if strings.Contains(body, `action="/agent/update"`) {
		t.Error("已是最新时不该有更新表单")
	}
}

func TestAgentPageUnknownArchCannotUpdate(t *testing.T) {
	reg := newRegistry(t)
	seedAgentWithVersion(t, reg, "a1b2c3d4", "0.4.0", "") // 旧版 agent 不上报 arch
	dist := seedDist(t, map[string][]byte{agentdist.Filename("0.4.9", "amd64"): []byte("x")})
	h, _, _ := newUIWithUpdates(t, dist, reg, "")

	body := get(h, "/agent").Body.String()
	if !strings.Contains(body, "架构未知") {
		t.Error("架构未知时应提示原因")
	}
	if strings.Contains(body, `action="/agent/update"`) {
		t.Error("架构未知时不能下发更新")
	}
}

func TestAgentUpdatePostQueuesRequest(t *testing.T) {
	reg := newRegistry(t)
	seedAgentWithVersion(t, reg, "a1b2c3d4", "0.4.0", "amd64")
	h, updates, al := newUIWithUpdates(t, nil, reg, "")

	rr := postUpdate(t, h, url.Values{"agentId": {"a1b2c3d4"}, "action": {"update"}}, map[string]string{
		"Origin": "https://intranet.example.com", "Sec-Fetch-Site": "same-origin",
	})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("POST /agent/update = %d", rr.Code)
	}
	if loc := rr.Header().Get("Location"); loc != "/agent?m=queued" {
		t.Fatalf("Location = %q", loc)
	}
	if _, ok := updates.Get("a1b2c3d4"); !ok {
		t.Fatal("请求没写进更新表")
	}
	entries, err := al.Tail(10)
	if err != nil || len(entries) == 0 || entries[len(entries)-1].Action != "agent.update.request" {
		t.Fatalf("审计未记录: %+v err=%v", entries, err)
	}
}

func TestAgentUpdatePostCancel(t *testing.T) {
	reg := newRegistry(t)
	seedAgentWithVersion(t, reg, "a1b2c3d4", "0.4.0", "amd64")
	h, updates, _ := newUIWithUpdates(t, nil, reg, "")
	if err := updates.Put(agentupdate.Request{AgentID: "a1b2c3d4"}); err != nil {
		t.Fatal(err)
	}

	rr := postUpdate(t, h, url.Values{"agentId": {"a1b2c3d4"}, "action": {"cancel"}}, nil)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/agent?m=cancelled" {
		t.Fatalf("取消结果 = %d %q", rr.Code, rr.Header().Get("Location"))
	}
	if _, ok := updates.Get("a1b2c3d4"); ok {
		t.Fatal("取消后请求应被删除")
	}
}

func TestAgentUpdatePostRejectsCrossOrigin(t *testing.T) {
	reg := newRegistry(t)
	seedAgentWithVersion(t, reg, "a1b2c3d4", "0.4.0", "amd64")
	h, updates, _ := newUIWithUpdates(t, nil, reg, "")

	rr := postUpdate(t, h, url.Values{"agentId": {"a1b2c3d4"}, "action": {"update"}}, map[string]string{
		"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site",
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("跨源应 403，得到 %d", rr.Code)
	}
	if _, ok := updates.Get("a1b2c3d4"); ok {
		t.Fatal("跨源请求不应写入更新表")
	}
}

func TestAgentUpdatePostUnknownAgent(t *testing.T) {
	reg := newRegistry(t)
	h, updates, _ := newUIWithUpdates(t, nil, reg, "")
	rr := postUpdate(t, h, url.Values{"agentId": {"nope"}, "action": {"update"}}, nil)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/agent?m=unknown" {
		t.Fatalf("未知 agent 结果 = %d %q", rr.Code, rr.Header().Get("Location"))
	}
	if len(updates.List()) != 0 {
		t.Fatal("未知 agent 不应写入请求")
	}
}

func TestAgentPageShowsPendingRequest(t *testing.T) {
	reg := newRegistry(t)
	seedAgentWithVersion(t, reg, "a1b2c3d4", "0.4.0", "amd64")
	h, updates, _ := newUIWithUpdates(t, nil, reg, "")
	if err := updates.Put(agentupdate.Request{AgentID: "a1b2c3d4"}); err != nil {
		t.Fatal(err)
	}

	body := get(h, "/agent").Body.String()
	for _, want := range []string{"已请求", "取消"} {
		if !strings.Contains(body, want) {
			t.Errorf("页面缺少 %q", want)
		}
	}
	if strings.Contains(body, `name="action" value="update"`) {
		t.Error("已请求时不应再显示更新表单")
	}
}
