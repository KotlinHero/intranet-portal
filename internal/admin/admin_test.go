package admin

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KotlinHero/intranet-portal/internal/audit"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

const testToken = "test-token"

type env struct {
	srv   *httptest.Server
	store *sites.Store
	audit *audit.Log
	dir   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()

	store, err := sites.Open(filepath.Join(dir, "sites.json"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	al, err := audit.Open(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatalf("open audit: %v", err)
	}

	ctl := New(store, al, testToken, nil, slog.Default())
	mux := http.NewServeMux()
	ctl.Register(mux)

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{srv: srv, store: store, audit: al, dir: dir}
}

func (e *env) do(t *testing.T, method, path, body string, token string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set(HeaderToken, token)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func TestAuthGuards(t *testing.T) {
	e := newEnv(t)

	res, _ := e.do(t, http.MethodPost, "/api/admin/sites", `{}`, "")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401，得到 %d", res.StatusCode)
	}
	res, _ = e.do(t, http.MethodPost, "/api/admin/sites", `{}`, "wrong")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误令牌应 401，得到 %d", res.StatusCode)
	}

	// 未配置 token 时整个管理接口禁用
	ctl := New(e.store, e.audit, "", nil, slog.Default())
	mux := http.NewServeMux()
	ctl.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	res2, err := http.Post(srv.URL+"/api/admin/sites", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("未配置 ADMIN_TOKEN 应 503，得到 %d", res2.StatusCode)
	}
}

func TestCreateAllocatesPortsAndBumpsRevision(t *testing.T) {
	e := newEnv(t)

	res, body := e.do(t, http.MethodPost, "/api/admin/sites",
		`{"slug":"demo","name":"卫生系统","target":"192.168.1.10:8080","entryPath":"/demo/index.html"}`, testToken)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("创建应 201，得到 %d: %v", res.StatusCode, body)
	}
	site := body["site"].(map[string]any)
	if site["localPort"].(float64) != 20000 {
		t.Fatalf("首个站点端口应为 20000，得到 %v", site["localPort"])
	}
	if body["revision"].(float64) != 1 {
		t.Fatalf("revision 应为 1，得到 %v", body["revision"])
	}

	_, body = e.do(t, http.MethodPost, "/api/admin/sites",
		`{"slug":"oa","name":"OA","target":"chis-server:80"}`, testToken)
	if body["site"].(map[string]any)["localPort"].(float64) != 20001 {
		t.Fatalf("第二个站点端口应为 20001，得到 %v", body["site"].(map[string]any)["localPort"])
	}

	// 重复 slug
	res, _ = e.do(t, http.MethodPost, "/api/admin/sites", `{"slug":"oa","name":"重复","target":"10.0.0.1:80"}`, testToken)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("重复 slug 应 409，得到 %d", res.StatusCode)
	}

	// 非法目标
	res, _ = e.do(t, http.MethodPost, "/api/admin/sites", `{"slug":"bad","name":"x","target":"127.0.0.1:80"}`, testToken)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("回环目标应 400，得到 %d", res.StatusCode)
	}
}

func TestUpdateAndDelete(t *testing.T) {
	e := newEnv(t)
	e.do(t, http.MethodPost, "/api/admin/sites", `{"slug":"oa","name":"OA","target":"10.0.0.5:80"}`, testToken)

	res, body := e.do(t, http.MethodPatch, "/api/admin/sites/oa", `{"enabled":false,"entryPath":"/oa/"}`, testToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("更新应 200，得到 %d: %v", res.StatusCode, body)
	}
	site := body["site"].(map[string]any)
	if site["enabled"].(bool) || site["entryPath"].(string) != "/oa/" {
		t.Fatalf("更新未生效: %v", site)
	}
	if body["revision"].(float64) != 2 {
		t.Fatalf("revision 应递增到 2，得到 %v", body["revision"])
	}

	res, _ = e.do(t, http.MethodPatch, "/api/admin/sites/nope", `{"enabled":true}`, testToken)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在的 slug 应 404，得到 %d", res.StatusCode)
	}

	res, _ = e.do(t, http.MethodDelete, "/api/admin/sites/oa", "", testToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("删除应 200，得到 %d", res.StatusCode)
	}
	if _, ok := e.store.BySlug("oa"); ok {
		t.Fatal("删除后不应还能查到")
	}
}

func TestAuditRecordsActorAndActions(t *testing.T) {
	e := newEnv(t)

	req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/api/admin/sites",
		strings.NewReader(`{"slug":"oa","name":"OA","target":"10.0.0.5:80"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(HeaderToken, testToken)
	req.Header.Set("Cf-Access-Authenticated-User-Email", "ops@example.com")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	entries, err := e.audit.Tail(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("应有 1 条审计，得到 %d", len(entries))
	}
	if entries[0].Actor != "ops@example.com" || entries[0].Action != "site.create" || entries[0].Slug != "oa" {
		t.Fatalf("审计内容不符: %+v", entries[0])
	}

	// 审计文件确实是 JSONL
	b, err := os.ReadFile(filepath.Join(e.dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"action":"site.create"`) {
		t.Fatalf("audit.log 内容不符: %s", b)
	}
}

func TestAdminListReturnsInternalFields(t *testing.T) {
	e := newEnv(t)
	e.do(t, http.MethodPost, "/api/admin/sites", `{"slug":"oa","name":"OA","target":"10.0.0.5:80"}`, testToken)

	res, body := e.do(t, http.MethodGet, "/api/admin/sites", "", testToken)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("应 200，得到 %d", res.StatusCode)
	}
	list := body["sites"].([]any)
	if len(list) != 1 {
		t.Fatalf("应返回 1 条，得到 %d", len(list))
	}
	first := list[0].(map[string]any)
	if first["target"] != "10.0.0.5:80" || first["localPort"] == nil {
		t.Fatalf("管理列表应包含 target/localPort: %v", first)
	}
}
