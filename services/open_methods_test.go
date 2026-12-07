package services

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// 体验优化 6：新建空库、命令行参数打开（文件关联）、拖拽打开共用同一套"挑出数据库文件"的规则。

func TestParseStartupFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.db")
	b := filepath.Join(dir, "b.sqlite3")
	txt := filepath.Join(dir, "notes.txt")
	for _, p := range []string{a, b, txt} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatalf("准备文件失败: %v", err)
		}
	}
	missing := filepath.Join(dir, "missing.db")

	got := ParseStartupFiles([]string{"--flag", a, missing, txt, b, dir, "-x.db"})
	if want := []string{a, b}; !reflect.DeepEqual(got, want) {
		t.Errorf("ParseStartupFiles = %v, want %v", got, want)
	}
	if got := ParseStartupFiles(nil); len(got) != 0 {
		t.Errorf("没有参数应返回空: %v", got)
	}

	// 第二个实例的相对路径按它自己的工作目录解析
	if got := ParseStartupFilesIn(dir, []string{"a.db"}); !reflect.DeepEqual(got, []string{a}) {
		t.Errorf("ParseStartupFilesIn 应按 workDir 解析相对路径，得到 %v", got)
	}
	if got := ParseStartupFilesIn(dir, []string{b}); !reflect.DeepEqual(got, []string{b}) {
		t.Errorf("ParseStartupFilesIn 不应改动绝对路径，得到 %v", got)
	}
}

func TestCreateDatabaseFile(t *testing.T) {
	qsvc, conn, _ := newQueryFixture(t)
	store := qsvc.store
	openPath := store.Path(conn)
	svc := NewDatabaseService(store, newTestAppData(t), testTasks())
	dir := t.TempDir()

	// 目录不存在时一并创建；没写扩展名时补 .db，返回实际使用的路径
	created := filepath.Join(dir, "nested", "brand-new")
	path, err := svc.CreateDatabaseFile(created, false)
	if err != nil {
		t.Fatalf("新建数据库失败: %v", err)
	}
	if path != created+".db" {
		t.Errorf("应补上 .db 扩展名，得到 %q", path)
	}
	if st, err := os.Stat(path); err != nil || st.Size() != 0 {
		t.Errorf("应生成一个空文件: %v, %+v", err, st)
	}
	// 空文件就是合法的空库，能直接打开（验证后关掉，后面的用例要覆盖这个文件）
	if info, err := svc.Open(path, false); err != nil {
		t.Errorf("新建的数据库应能打开: %v", err)
	} else if err := svc.Close(info.ConnID); err != nil {
		t.Fatalf("关闭连接失败: %v", err)
	}

	// 已存在的文件：不显式覆盖就拒绝，内容原样保留
	if err := os.WriteFile(path, []byte("not empty"), 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
	if _, err := svc.CreateDatabaseFile(path, false); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Errorf("目标已存在应报「已存在」，得到 %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "not empty" {
		t.Errorf("被拒绝时原文件不应改动: %q", data)
	}

	// 显式覆盖：文件清空，桌边的日志文件一并删掉
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.WriteFile(path+suffix, []byte("x"), 0o644); err != nil {
			t.Fatalf("写日志文件失败: %v", err)
		}
	}
	if got, err := svc.CreateDatabaseFile(path, true); err != nil || got != path {
		t.Fatalf("覆盖新建失败: %q, %v", got, err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() != 0 {
		t.Errorf("覆盖后应是空文件: %v, %+v", err, st)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Errorf("桌边的 %s 应被删除（err=%v）", suffix, err)
		}
	}

	// 正在应用里打开的文件不能被覆盖：删掉正在使用的文件会让连接指向已删除的数据
	if _, err := svc.CreateDatabaseFile(openPath, true); err == nil || !strings.Contains(err.Error(), "打开") {
		t.Errorf("覆盖正在打开的数据库应被拒绝，得到 %v", err)
	}
	if _, err := os.Stat(openPath); err != nil {
		t.Errorf("正在打开的数据库文件不应被删除: %v", err)
	}

	if _, err := svc.CreateDatabaseFile("  ", false); err == nil {
		t.Errorf("空路径应报错")
	}
}

func TestOpenFilesQueuedUntilTaken(t *testing.T) {
	svc := NewDatabaseService(nil, newTestAppData(t), testTasks())
	svc.AddOpenFiles(nil)
	if got := svc.TakeOpenFiles(); len(got) != 0 {
		t.Errorf("没有登记过文件时应取到空: %v", got)
	}

	// 多次登记的文件按先后顺序一起取走，取后清空
	svc.AddOpenFiles([]string{"a.db"})
	svc.AddOpenFiles([]string{"b.db", "c.db"})
	if got := svc.TakeOpenFiles(); !reflect.DeepEqual(got, []string{"a.db", "b.db", "c.db"}) {
		t.Errorf("应按顺序取到全部文件，得到 %v", got)
	}
	if got := svc.TakeOpenFiles(); len(got) != 0 {
		t.Errorf("文件只应交付一次: %v", got)
	}
	// 取走之后再登记的（拖放、第二个实例）能再次取到
	svc.AddOpenFiles([]string{"d.db"})
	if got := svc.TakeOpenFiles(); !reflect.DeepEqual(got, []string{"d.db"}) {
		t.Errorf("取走之后登记的文件应能再次取到: %v", got)
	}
}

func TestDropFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "dropped.db")
	notes := filepath.Join(dir, "notes.txt")
	for _, p := range []string{a, notes} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatalf("准备文件失败: %v", err)
		}
	}
	svc := NewDatabaseService(nil, newTestAppData(t), testTasks())

	// 混着拖进来：只有数据库文件进队列
	svc.DropFiles([]string{notes, a})
	if got := svc.TakeOpenFiles(); !reflect.DeepEqual(got, []string{a}) {
		t.Errorf("拖放应只登记数据库文件，得到 %v", got)
	}
	// 一个数据库都没有：什么都不登记（单测环境没有应用实例，提示事件发不出去，只验证不登记、不 panic）
	svc.DropFiles([]string{notes})
	if got := svc.TakeOpenFiles(); len(got) != 0 {
		t.Errorf("非数据库文件不应登记: %v", got)
	}
	svc.DropFiles(nil)
}
