package appdata

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/redjack/redsqlite/domain"
)

// 体验优化 10：工作现场（打开的库 + SQL 页签草稿）落盘，下次启动恢复。
func TestSessionRoundTrip(t *testing.T) {
	s := newTestStore(t)
	if got := s.LoadSession(); len(got.Open) != 0 || len(got.Tabs) != 0 {
		t.Fatalf("没有记录时应得到空现场: %+v", got)
	}

	want := domain.Session{
		Open:   []domain.SessionDB{{Path: `C:\d\a.db`}, {Path: `C:\d\b.db`, ReadOnly: true}},
		Active: `C:\d\b.db`,
		Tabs: []domain.SessionTab{
			{Path: `C:\d\a.db`, Title: "查询 1", SQL: "SELECT 1;\n"},
			{Path: `C:\d\b.db`, Title: "查询 2", SQL: "SELECT '中文';", Active: true},
		},
	}
	if err := s.SaveSession(want); err != nil {
		t.Fatalf("保存会话失败: %v", err)
	}
	if got := s.LoadSession(); !reflect.DeepEqual(got, want) {
		t.Fatalf("读回的会话不一致:\n got %+v\nwant %+v", got, want)
	}

	// 全部关掉后覆盖成空现场，下次启动不再恢复
	if err := s.SaveSession(domain.Session{}); err != nil {
		t.Fatalf("保存空会话失败: %v", err)
	}
	if got := s.LoadSession(); len(got.Open) != 0 || got.Active != "" || len(got.Tabs) != 0 {
		t.Fatalf("覆盖后应得到空现场: %+v", got)
	}
}

func TestSessionCorruptFileQuarantined(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.json")
	if err := os.WriteFile(path, []byte("{\"open\": [\"C:\\\\d\\\\a.db\""), 0o644); err != nil {
		t.Fatal(err)
	}
	got := (&Store{dir: dir}).LoadSession()
	if len(got.Open) != 0 {
		t.Fatalf("损坏的会话文件应回落空现场: %+v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("损坏文件应被移走，stat err = %v", err)
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Fatalf("损坏文件应保留为副本: %v", err)
	}
}
