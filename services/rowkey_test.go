package services

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/redjack/redsqlite/repository"
)

// newRowKeyFixture 建一个小库：有主键表（含重名列）、复合主键表、无主键表。
func newRowKeyFixture(t *testing.T) (*DataService, string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rowkey.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	store := repository.NewStore()
	info, err := store.Open(path, false, false)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db, _ := store.DB(info.ConnID)
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT, score REAL);
		INSERT INTO users VALUES (1, 'dup', 1.0), (2, 'dup', 2.0), (3, 'other', 3.0);
		CREATE TABLE cmp (a INT, b INT, v TEXT, PRIMARY KEY (a, b));
		INSERT INTO cmp VALUES (1, 1, 'x'), (1, 2, 'y');
		CREATE TABLE nopk (v TEXT);
		INSERT INTO nopk VALUES ('p'), ('q');`); err != nil {
		t.Fatalf("初始化测试库失败: %v", err)
	}
	return NewDataService(store, testTasks()), info.ConnID, db
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	return n
}

// 加固点实证：行定位字段（key）来自前端，后端没校验它是不是主键 / rowid。以非主键列
// 作 key 时，一次「更新单元格」会改掉所有匹配的行，删除与复制同理。
func TestRowKeyMustBeKeyColumns(t *testing.T) {
	svc, conn, db := newRowKeyFixture(t)

	// 正常定位：主键、复合主键、无主键表的 rowid
	if n, err := svc.UpdateCell(conn, "users", map[string]any{"id": float64(1)}, "score", 9.5); err != nil || n != 1 {
		t.Fatalf("按主键更新失败: n=%d err=%v", n, err)
	}
	if _, err := svc.UpdateCell(conn, "cmp", map[string]any{"a": float64(1), "b": float64(2)}, "v", "z"); err != nil {
		t.Fatalf("按复合主键更新失败: %v", err)
	}
	if _, err := svc.UpdateCell(conn, "nopk", map[string]any{"__rowid__": float64(2)}, "v", "r"); err != nil {
		t.Fatalf("按 rowid 更新失败: %v", err)
	}

	// 非主键列作 key：必须拒绝，且数据不得被改动
	if _, err := svc.UpdateCell(conn, "users", map[string]any{"name": "dup"}, "score", 0.0); err == nil {
		t.Error("以非主键列作行定位字段应被拒绝")
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM users WHERE score = 0`); n != 0 {
		t.Errorf("被拒绝的更新不应改动数据，实际改了 %d 行", n)
	}
	// 复合主键只给一列：定位不唯一，拒绝
	if _, err := svc.UpdateCell(conn, "cmp", map[string]any{"a": float64(1)}, "v", "bad"); err == nil {
		t.Error("复合主键只给一列时应被拒绝")
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM cmp WHERE v = 'bad'`); n != 0 {
		t.Errorf("被拒绝的更新不应改动数据，实际改了 %d 行", n)
	}

	// 删除、复制、读取 BLOB 同理
	if _, err := svc.DeleteRows(conn, "users", []map[string]any{{"name": "dup"}}); err == nil {
		t.Error("以非主键列删除应被拒绝")
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM users`); n != 3 {
		t.Errorf("被拒绝的删除不应改动数据，实际剩 %d 行", n)
	}
	if _, err := svc.DuplicateRows(conn, "users", []map[string]any{{"name": "dup"}}); err == nil {
		t.Error("以非主键列复制应被拒绝")
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM users`); n != 3 {
		t.Errorf("被拒绝的复制不应改动数据，实际 %d 行", n)
	}
	if _, err := svc.GetCellBlob(conn, "users", map[string]any{"name": "dup"}, "score"); err == nil {
		t.Error("以非主键列读取单元格应被拒绝")
	}
	// 混在合法 key 里的非法 key（批量删除的第二条）同样整体拒绝
	if _, err := svc.DeleteRows(conn, "users", []map[string]any{{"id": float64(3)}, {"name": "dup"}}); err == nil {
		t.Error("批量删除中夹带非主键 key 应整体拒绝")
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM users`); n != 3 {
		t.Errorf("被拒绝的删除不应改动数据，实际剩 %d 行", n)
	}

	// 行不存在的普通情况：更新报「没有匹配的行」
	if _, err := svc.UpdateCell(conn, "users", map[string]any{"id": float64(999)}, "score", 1.0); err == nil {
		t.Error("更新不存在的行应报错")
	}
}
