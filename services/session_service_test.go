package services

import (
	"testing"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/appdata"
)

// 体验优化 10：工作现场的落盘与清洗。
func TestSessionServiceRoundTrip(t *testing.T) {
	svc := NewSessionService(newTestAppData(t))
	if got := svc.Load(); len(got.Open) != 0 || got.Active != "" {
		t.Fatalf("没有记录时应得到空现场: %+v", got)
	}
	want := domain.Session{
		Open:   []domain.SessionDB{{Path: `C:\d\a.db`}, {Path: `C:\d\b.db`, ReadOnly: true}},
		Active: `C:\d\b.db`,
		Tabs:   []domain.SessionTab{{Path: `C:\d\a.db`, Title: "查询 1", SQL: "SELECT 1;", Active: true}},
	}
	svc.Save(want)
	got := svc.Load()
	if len(got.Open) != 2 || !got.Open[1].ReadOnly || got.Active != want.Active || len(got.Tabs) != 1 ||
		got.Tabs[0].SQL != "SELECT 1;" || !got.Tabs[0].Active {
		t.Fatalf("读回的会话不一致: %+v", got)
	}
}

func TestSanitizeSession(t *testing.T) {
	path := func(i int) string { return `C:\d\` + string(rune('a'+i)) + `.db` }
	var dbs []domain.SessionDB
	for i := 0; i < maxSessionDatabases+5; i++ {
		dbs = append(dbs, domain.SessionDB{Path: path(i)})
	}
	dbs = append(dbs, domain.SessionDB{Path: ""}, domain.SessionDB{Path: `c:\D\A.DB`}) // 空路径、重复（大小写不同）

	got := sanitizeSession(domain.Session{
		Open:   dbs,
		Active: `c:\d\nope.db`, // 不在打开列表里
		Tabs: []domain.SessionTab{
			{Path: path(0), SQL: "SELECT 1;", Active: true},
			{Path: path(0), SQL: "SELECT 2;", Active: true},                  // 第二个"当前页签"不算数
			{Path: `C:\d\closed.db`, SQL: "SELECT 3;"},                       // 所属库不在现场里
			{Path: path(1), SQL: string(make([]byte, maxSessionSQLBytes+1))}, // 超限草稿
		},
	})
	if len(got.Open) != maxSessionDatabases {
		t.Fatalf("打开的库应截断到 %d 个，得到 %d", maxSessionDatabases, len(got.Open))
	}
	if got.Active != "" {
		t.Errorf("激活库不在打开列表里时应清空，得到 %q", got.Active)
	}
	// 同一个库的两个页签都保留；只有第一个"当前页签"算数
	if len(got.Tabs) != 2 || got.Tabs[0].SQL != "SELECT 1;" || !got.Tabs[0].Active ||
		got.Tabs[1].SQL != "SELECT 2;" || got.Tabs[1].Active {
		t.Errorf("应留下所属库在现场、未超限的两条草稿（只有第一条是当前页签），得到 %+v", got.Tabs)
	}
}

func TestSanitizeSessionActiveFold(t *testing.T) {
	got := sanitizeSession(domain.Session{
		Open:   []domain.SessionDB{{Path: `C:\d\A.db`}},
		Active: `c:\d\a.db`,
	})
	if got.Active != `C:\d\A.db` {
		t.Errorf("激活库按大小写不敏感匹配，并以打开列表里的写法为准，得到 %q", got.Active)
	}
}

// 保存失败（目录建不出来）不 panic、不返回错误给前端：会话不是关键数据。
func TestSessionServiceSaveFailureIsLogged(t *testing.T) {
	svc := NewSessionService(&appdata.Store{})
	svc.Save(domain.Session{Open: []domain.SessionDB{{Path: "x.db"}}})
}
