package agentupdate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStorePersistsAndDeletes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent_updates.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Request{AgentID: "aaaa", RequestedBy: "portal-session"}); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get("aaaa")
	if !ok {
		t.Fatal("刚写入的请求应能读到")
	}
	if got.State != "pending" || got.RequestedAt.IsZero() {
		t.Fatalf("默认值不对: %+v", got)
	}

	// 重新打开：请求必须还在（门户重启不能把"已下发"弄丢）。
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Get("aaaa"); !ok {
		t.Fatal("重新加载后请求丢了")
	}

	if err := s2.Delete("aaaa"); err != nil {
		t.Fatal(err)
	}
	s3, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s3.Get("aaaa"); ok {
		t.Fatal("删除后不应再读到")
	}
}

func TestStoreOverwriteAndList(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "agent_updates.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Request{AgentID: "bbbb"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Request{AgentID: "aaaa"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Request{AgentID: "aaaa", TargetVersion: "0.4.9"}); err != nil {
		t.Fatal(err)
	}
	list := s.List()
	if len(list) != 2 || list[0].AgentID != "aaaa" || list[1].AgentID != "bbbb" {
		t.Fatalf("List = %+v", list)
	}
	if list[0].TargetVersion != "0.4.9" {
		t.Fatalf("覆盖写入失败: %+v", list[0])
	}
}

func TestExpired(t *testing.T) {
	now := time.Now()
	if (Request{RequestedAt: now.Add(-3 * time.Hour)}).Expired(now) != true {
		t.Fatal("3 小时前的请求应视为超时")
	}
	if (Request{RequestedAt: now.Add(-time.Minute)}).Expired(now) {
		t.Fatal("刚下发的请求不该超时")
	}
}

func TestOpenRejectsNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent_updates.json")
	body := "{\"schemaVersion\":9,\"requests\":[]}"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("更高的 schemaVersion 应报错")
	}
}

func TestPutRejectsEmptyAgentID(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "agent_updates.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Request{}); err == nil {
		t.Fatal("空 agentId 应报错")
	}
}
