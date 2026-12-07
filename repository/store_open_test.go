package repository

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 打开失败的归类（体验优化 9）：连通性检查失败以前一律报"文件可能已损坏"，
// 实测别的连接持有排他锁时等满 busy_timeout 后也是这么报的，把用户引向错误的排查方向。
func TestWrapOpenError(t *testing.T) {
	base := errors.New("database is locked (5) (SQLITE_BUSY)")
	cases := []struct {
		name   string
		rc     int
		want   string
		banned string
	}{
		{"busy", 5, "打开数据库失败", "损坏"},
		{"busy 的扩展码按主码归类", 517, "打开数据库失败", "损坏"},
		{"locked", 6, "打开数据库失败", "损坏"},
		{"cantopen", 14, "打开数据库失败", "损坏"},
		{"readonly", 8, "打开数据库失败", "损坏"},
		{"nomem", 7, "打开数据库失败", "损坏"},
		{"corrupt", 11, "文件可能已损坏", ""},
		{"ioerr", 10, "文件可能已损坏", ""},
		{"notadb", 26, "文件可能已损坏", ""},
	}
	for _, c := range cases {
		err := wrapOpenError(c.rc, base)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 期望包含 %q，得到 %v", c.name, c.want, err)
		}
		if c.banned != "" && err != nil && strings.Contains(err.Error(), c.banned) {
			t.Errorf("%s: 不应包含 %q，得到 %v", c.name, c.banned, err)
		}
		if !errors.Is(err, base) {
			t.Errorf("%s: 应保留原始错误供 errors.Is 判断", c.name)
		}
	}
}

// 不是驱动错误（没有结果码）时按未知原因报告，同样不提损坏。
func TestOpenErrorWithoutCode(t *testing.T) {
	raw := errors.New("something odd")
	err := openError(raw)
	if err == nil || !strings.HasPrefix(err.Error(), "打开数据库失败: ") || strings.Contains(err.Error(), "损坏") {
		t.Fatalf("期望通用的打开失败，得到 %v", err)
	}
	if !errors.Is(err, raw) {
		t.Fatal("应保留原始错误")
	}
}

// 实测场景：另一个句柄持有排他锁时打开同一个文件，等满 busy_timeout 后失败，
// 提示不应说"文件可能已损坏"。
func TestOpenLockedIsNotCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("打开占位连接失败: %v", err)
	}
	t.Cleanup(func() { _ = other.Close() })
	// 单连接：持有排他锁的和执行 ROLLBACK 的必须是同一个连接
	other.SetMaxOpenConns(1)
	if _, err := other.Exec("CREATE TABLE a (x)"); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	if _, err := other.Exec("BEGIN EXCLUSIVE"); err != nil {
		t.Fatalf("加排他锁失败: %v", err)
	}
	defer func() {
		_, _ = other.Exec("ROLLBACK")
	}()

	store := NewStore()
	t.Cleanup(func() { _ = store.Close() })
	_, err = store.Open(path, false, false)
	if err == nil {
		t.Fatal("被排他锁住时打开应失败")
	}
	if strings.Contains(err.Error(), "损坏") {
		t.Fatalf("被占用不应报成损坏: %v", err)
	}
	if !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("应保留驱动的原始信息: %v", err)
	}
}
