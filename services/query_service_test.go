package services

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/internal/appdata"
	"github.com/redjack/redsqlite/repository"
)

// newQueryFixture 构造查询服务与一个空库；配置目录指向临时目录
// （appdata 经 os.UserConfigDir 定位，测试不得读写真实的 %APPDATA%）。
func newQueryFixture(t *testing.T) (*QueryService, string, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	apps, err := appdata.New()
	if err != nil {
		t.Fatalf("初始化配置存储失败: %v", err)
	}
	path := filepath.Join(dir, "query.db")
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
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY); CREATE TABLE log (msg TEXT);`); err != nil {
		t.Fatalf("初始化测试库失败: %v", err)
	}
	return NewQueryService(store, apps, testTasks()), info.ConnID, db
}

// triggerSQL 带多条体语句的触发器（体内分号不属于语句边界）。
const triggerSQL = "CREATE TRIGGER trg AFTER INSERT ON t " +
	"BEGIN INSERT INTO log(msg) VALUES ('new'); UPDATE log SET msg = msg || '!'; END;"

// 回归：触发器体内的分号曾被当作语句边界——单条执行被判成多语句，
// SQL 页无法创建任何带分号体的触发器。
func TestExecuteCreatesTrigger(t *testing.T) {
	svc, conn, db := newQueryFixture(t)

	items, err := svc.Preview(triggerSQL)
	if err != nil || len(items) != 1 {
		t.Fatalf("预检应识别为 1 条语句: %d 项 err=%v", len(items), err)
	}
	if items[0].Dangerous || items[0].Kind != "exec" {
		t.Fatalf("触发器 DDL 不应判为危险语句: %+v", items[0])
	}

	res, err := svc.Execute(conn, triggerSQL)
	if err != nil {
		t.Fatalf("单条执行触发器 DDL 失败: %v", err)
	}
	if res.IsQuery {
		t.Fatalf("触发器 DDL 应为写入类语句")
	}

	if _, err := db.Exec(`INSERT INTO t VALUES (1)`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	if n := countVia(t, db, `SELECT COUNT(*) FROM log WHERE msg = 'new!'`); n != 1 {
		t.Fatalf("触发器未生效: log 行数 %d", n)
	}
}

// 触发器与其它语句混排的多语句（事务包裹）同样可执行；失败时整体回滚。
func TestExecuteBatchWithTrigger(t *testing.T) {
	svc, conn, db := newQueryFixture(t)

	batch, err := svc.ExecuteBatch(conn, triggerSQL+"\nINSERT INTO t VALUES (2);\nUPDATE t SET id = 3 WHERE id = 2;")
	if err != nil {
		t.Fatalf("多语句执行失败: %v", err)
	}
	if batch.FailedIndex != -1 || batch.RolledBack {
		t.Fatalf("多语句应全部成功: failedIndex=%d items=%+v", batch.FailedIndex, batch.Items)
	}
	if n := countVia(t, db, `SELECT COUNT(*) FROM log WHERE msg = 'new!'`); n != 1 {
		t.Fatalf("触发器未随多语句生效: log 行数 %d", n)
	}

	_, _ = db.Exec(`DROP TRIGGER trg`)
	batch, err = svc.ExecuteBatch(conn, triggerSQL+"\nINSERT INTO missing_table VALUES (1);")
	if err != nil {
		t.Fatalf("多语句执行应返回结构化结果而非 error: %v", err)
	}
	if batch.FailedIndex != 1 || !batch.RolledBack {
		t.Fatalf("第 2 条失败应整体回滚: failedIndex=%d rolledBack=%v", batch.FailedIndex, batch.RolledBack)
	}
	if n := countVia(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger'`); n != 0 {
		t.Fatalf("回滚后触发器不应存在: %d", n)
	}
}

// 回归：WITH 开头的写入语句与 REPLACE INTO 曾逃过危险检测与类型判断——
// WITH … DELETE 被当成查询（不弹确认、没有"影响行数"），小写的 insert or replace
// 与 REPLACE INTO 不触发确认。
func TestPreviewFlagsCteWritesAndReplace(t *testing.T) {
	svc, conn, db := newQueryFixture(t)
	for _, sqlText := range []string{
		"with x as (select 1) delete from log",
		"WITH x AS (SELECT 1) UPDATE log SET msg = 'x'",
		"replace into t (id) values (1)",
		"insert or replace into t (id) values (1)",
	} {
		items, err := svc.Preview(sqlText)
		if err != nil || len(items) != 1 {
			t.Fatalf("预检 %q 失败: %d 项 err=%v", sqlText, len(items), err)
		}
		if !items[0].Dangerous || items[0].Kind != "exec" {
			t.Errorf("%q 应判为危险的写入语句，实际 %+v", sqlText, items[0])
		}
	}
	items, err := svc.Preview("WITH x AS (SELECT 1) SELECT * FROM x")
	if err != nil || len(items) != 1 || items[0].Dangerous || items[0].Kind != "query" {
		t.Errorf("查询类 CTE 应判为普通查询，实际 %+v err=%v", items, err)
	}

	// 执行：按写入反馈影响行数，而不是返回空结果集
	if _, err := db.Exec(`INSERT INTO log VALUES ('a'), ('b')`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	res, err := svc.Execute(conn, "WITH x AS (SELECT 1) DELETE FROM log")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if res.IsQuery || res.RowsAffected != 2 {
		t.Errorf("CTE 删除应按写入反馈: %+v", res)
	}
	if n := countVia(t, db, `SELECT COUNT(*) FROM log`); n != 0 {
		t.Errorf("log 应已清空，实际 %d 行", n)
	}
}

// 回归：INSERT … RETURNING 曾显示"影响 0 行"且不展示返回的行。
func TestExecuteReturningShowsRows(t *testing.T) {
	svc, conn, db := newQueryFixture(t)

	items, err := svc.Preview("insert into t (id) values (7) returning id")
	if err != nil || len(items) != 1 {
		t.Fatalf("预检失败: %d 项 err=%v", len(items), err)
	}
	if items[0].Kind != "query" || items[0].Dangerous {
		t.Errorf("RETURNING 语句应按查询类型预检且不危险: %+v", items[0])
	}

	res, err := svc.Execute(conn, "insert into t (id) values (7) returning id")
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !res.IsQuery || len(res.Rows) != 1 || res.RowsAffected != 1 {
		t.Errorf("RETURNING 应返回 1 行并报告写入 1 行: %+v", res)
	}
	if n := countVia(t, db, `SELECT COUNT(*) FROM t WHERE id = 7`); n != 1 {
		t.Errorf("数据应已写入，实际 %d 行", n)
	}

	// 危险判定不受 RETURNING 影响
	items, _ = svc.Preview("with x as (select 1) delete from t returning *")
	if len(items) != 1 || !items[0].Dangerous {
		t.Errorf("带 RETURNING 的整表删除仍应判为危险: %+v", items)
	}
}

// 导出会重新执行 SQL：带 RETURNING 的写入按查询分类（要取回返回行），若导出入口放行，
// 就会再写一遍数据。必须在导出入口显式拒绝。
func TestExportRejectsWriteReturning(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	exporter := NewExportService(qsvc.store, qsvc.apps, testTasks())
	out := filepath.Join(t.TempDir(), "returning.csv")

	_, err := exporter.ExportQueryResult(conn, "INSERT INTO t (id) VALUES (9) RETURNING id", "csv", out)
	if err == nil || !strings.Contains(err.Error(), "RETURNING") {
		t.Fatalf("导出带 RETURNING 的写入应被拒绝并说明原因: %v", err)
	}
	if n := countVia(t, db, `SELECT COUNT(*) FROM t WHERE id = 9`); n != 0 {
		t.Errorf("被拒绝的导出不应执行写入，实际 %d 行", n)
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Errorf("被拒绝的导出不应产生文件")
	}

	// 普通查询仍可导出（CSV 带 UTF-8 BOM + 表头）
	res, err := exporter.ExportQueryResult(conn, "SELECT id FROM t", "csv", out)
	if err != nil {
		t.Fatalf("普通查询导出失败: %v", err)
	}
	if data, readErr := os.ReadFile(out); readErr != nil || !strings.Contains(string(data), "id") {
		t.Errorf("普通查询导出内容异常: err=%v res=%+v", readErr, res)
	}
}
