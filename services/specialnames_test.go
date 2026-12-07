package services

import (
	"context"
	"database/sql"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/appdata"
	"github.com/redjack/redsqlite/internal/tabular"
)

// specialTable / specialView 表名与列名覆盖标识符白名单以外的各类字符。
const (
	specialTable = `ord"er;--（2024）[x]`
	specialView  = `v（订单）+`
)

// countObjects 统计 sqlite_master 中指定类型的对象数。
func countObjects(t *testing.T, db *sql.DB, typ, name string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?`, typ, name).Scan(&n); err != nil {
		t.Fatalf("查询对象失败: %v", err)
	}
	return n
}

// newTestAppData 构造配置目录指向临时目录的设置存储
// （appdata 经 os.UserConfigDir 定位，测试不得读写真实的 %APPDATA%）。
func newTestAppData(t *testing.T) *appdata.Store {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	apps, err := appdata.New()
	if err != nil {
		t.Fatalf("初始化配置存储失败: %v", err)
	}
	return apps
}

// 回归（P2-14）：表名/列名含白名单以外的字符（经 SQL 页或外部工具建出）时，结构编辑、
// 建索引、表重建全部报"标识符包含非法字符"。已有对象只要求能安全引用；
// 字符白名单只约束用户新建的名字。
func TestSpecialNamesStructureOps(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	const ddl = `CREATE TABLE "ord""er;--（2024）[x]" ("id" INTEGER PRIMARY KEY, "count+1" TEXT, "金额（元）" REAL);
		INSERT INTO "ord""er;--（2024）[x]" VALUES (1, 'a', 1.5), (2, 'b', 2.5);
		CREATE INDEX "idx+金额" ON "ord""er;--（2024）[x]" ("金额（元）");
		CREATE TRIGGER "trg(计数)" AFTER INSERT ON "ord""er;--（2024）[x]" BEGIN INSERT INTO logs(msg) VALUES ('new'); END;`
	if _, err := db.Exec(ddl); err != nil {
		t.Fatalf("建表失败: %v", err)
	}

	if _, err := svc.GetTableStructure(conn, specialTable); err != nil {
		t.Fatalf("读取表结构失败: %v", err)
	}

	// 表重建：把特殊列名改成规范名字，其余特殊名字原样保留（这正是用户摆脱特殊列名的出口）
	rd := domain.TableRedesign{
		Table: specialTable,
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "count+1", NewName: "count_total", Type: "TEXT"},
			{Name: "金额（元）", Type: "REAL"},
			{Name: "", NewName: "note", Type: "TEXT"},
		},
	}
	preview, err := svc.PreviewTableRedesign(conn, rd)
	if err != nil || preview.Blocked != "" {
		t.Fatalf("重建预览不应阻断: blocked=%q err=%v", preview.Blocked, err)
	}
	// 临时表名由已有表名派生：替换白名单以外的字符后仍是合法的新名字
	const tempQuoted = `"__rs_tmp_ord_er_--_2024__x_"`
	if len(preview.SQL) < 2 || !strings.Contains(preview.SQL[0], tempQuoted+" (") || !strings.Contains(preview.SQL[1], "INTO "+tempQuoted) {
		t.Errorf("建表与拷数据语句应使用派生的临时表名: %v", preview.SQL)
	}
	if !strings.Contains(preview.SQL[1], `SELECT "id", "count+1", "金额（元）" FROM "ord""er;--（2024）[x]"`) {
		t.Errorf("拷数据应按原有特殊列名读取: %s", preview.SQL[1])
	}
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	cols, err := svc.GetTableColumns(conn, specialTable)
	if err != nil || len(cols) != 4 || cols[1].Name != "count_total" || cols[2].Name != "金额（元）" || cols[3].Name != "note" {
		t.Fatalf("重建后列清单不符: %+v err=%v", cols, err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM "ord""er;--（2024）[x]" WHERE "金额（元）" > 2`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("重建后数据不符: n=%d err=%v", n, err)
	}
	if got := countObjects(t, db, "index", "idx+金额"); got != 1 {
		t.Fatalf("重建后索引应保留: %d", got)
	}
	if got := countObjects(t, db, "trigger", "trg(计数)"); got != 1 {
		t.Fatalf("重建后触发器应保留: %d", got)
	}
	// 重建后表上的触发器照常工作
	if _, err := db.Exec(`INSERT INTO "ord""er;--（2024）[x]" (id) VALUES (3)`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("触发器应在重建后继续生效: n=%d err=%v", n, err)
	}

	// 新列名仍是新建的名字：白名单以外的字符照旧阻断
	p2, err := svc.PreviewTableRedesign(conn, domain.TableRedesign{
		Table: specialTable,
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "count_total", Type: "TEXT"},
			{Name: "金额（元）", Type: "REAL"},
			{Name: "note", Type: "TEXT"},
			{Name: "", NewName: "new;col", Type: "TEXT"},
		},
	})
	if err != nil || p2.Blocked == "" || !strings.Contains(p2.Blocked, "非法") {
		t.Errorf("新增列名含白名单以外的字符应阻断: blocked=%q err=%v", p2.Blocked, err)
	}

	// 结构编辑：在特殊名字的表上加列
	if _, err := svc.ApplyTableOp(conn, domain.TableOp{Kind: "addColumn", Table: specialTable,
		ColumnSpec: &domain.ColumnSpec{Name: "extra", Type: "INTEGER", Default: "0"}}); err != nil {
		t.Fatalf("加列失败: %v", err)
	}
	// 改表名：已有表名不受白名单限制，新表名仍受限
	if _, err := db.Exec(`CREATE TABLE "t+x（1）" (a TEXT)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if _, err := svc.ApplyTableOp(conn, domain.TableOp{Kind: "renameTable", Table: "t+x（1）", NewName: "t_plus"}); err != nil {
		t.Fatalf("改表名失败: %v", err)
	}
	if got := countObjects(t, db, "table", "t_plus"); got != 1 {
		t.Fatalf("改表名后应能查到新表名: %d", got)
	}
	if _, err := svc.ApplyTableOp(conn, domain.TableOp{Kind: "renameTable", Table: "t_plus", NewName: "bad;name"}); err == nil {
		t.Errorf("新表名含白名单以外的字符应被拒绝")
	}

	// 建索引：自动命名的索引名由特殊表名/列名派生，必须是合法的新名字
	idxName, err := svc.ApplyCreateIndex(conn, domain.CreateIndexSpec{Table: specialTable, Columns: []string{"count_total"}})
	if err != nil {
		t.Fatalf("建索引失败: %v", err)
	}
	if got := countObjects(t, db, "index", idxName); got != 1 {
		t.Fatalf("索引应已创建: %q", idxName)
	}
	// 显式指定的新索引名仍走白名单
	if _, err := svc.ApplyCreateIndex(conn, domain.CreateIndexSpec{Table: specialTable, Name: "i+x", Columns: []string{"count_total"}}); err == nil {
		t.Errorf("新索引名含白名单以外的字符应被拒绝")
	}

	// 删除特殊名字的索引与触发器
	if err := svc.DropTrigger(conn, "trg(计数)"); err != nil {
		t.Fatalf("删除触发器失败: %v", err)
	}
	if err := svc.DropIndex(conn, "idx+金额"); err != nil {
		t.Fatalf("删除索引失败: %v", err)
	}
}

// 回归（P2-14）：导出、导入与视图设计器对特殊名字同样不可用。
func TestSpecialNamesExportImportView(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE TABLE "t+x（1）" ("金额（元）" REAL);
		INSERT INTO "t+x（1）" VALUES (1.5);
		CREATE VIEW "v（订单）+" AS SELECT 1 AS n;`); err != nil {
		t.Fatalf("准备失败: %v", err)
	}

	// 导出整表
	out := filepath.Join(t.TempDir(), "special.csv")
	res, err := NewExportService(svc.store, newTestAppData(t), testTasks()).ExportTable(conn, "t+x（1）", "csv", out)
	if err != nil || res.Rows != 1 {
		t.Fatalf("导出失败: %+v err=%v", res, err)
	}

	// 导入：目标表与目标列都是已有名字
	rows := [][]string{{"2.5"}, {"3.5"}}
	i := 0
	imp, err := tabular.Import(context.Background(), db, tabular.ImportRequest{Table: "t+x（1）", Mapping: []string{"金额（元）"}},
		func() ([]string, error) {
			if i >= len(rows) {
				return nil, io.EOF
			}
			i++
			return rows[i-1], nil
		}, nil)
	if err != nil || imp.Inserted != 2 {
		t.Fatalf("导入失败: %+v err=%v", imp, err)
	}

	// 视图设计器：修改（未改名）与删除特殊名字的视图
	p, err := svc.PreviewAlterView(conn, domain.ViewSpec{Name: specialView, Body: "SELECT 2 AS n"})
	if err != nil || p.Blocked != "" || len(p.SQL) != 2 ||
		!strings.Contains(p.SQL[0], `DROP VIEW "v（订单）+"`) || !strings.Contains(p.SQL[1], `CREATE VIEW "v（订单）+" AS`) {
		t.Fatalf("修改特殊名字的视图应可预览: %+v err=%v", p, err)
	}
	if err := svc.ApplyAlterView(conn, domain.ViewSpec{Name: specialView, Body: "SELECT 2 AS n"}); err != nil {
		t.Fatalf("修改视图失败: %v", err)
	}
	// 改成白名单以外的名字仍是新建名字，应阻断
	if p, err = svc.PreviewAlterView(conn, domain.ViewSpec{OldName: specialView, Name: "v+x", Body: "SELECT 2 AS n"}); err != nil || p.Blocked == "" {
		t.Fatalf("改名为含白名单以外字符的名字应阻断: %+v err=%v", p, err)
	}
	if err := svc.DropView(conn, specialView); err != nil {
		t.Fatalf("删除视图失败: %v", err)
	}
	if got := countObjects(t, db, "view", specialView); got != 0 {
		t.Fatalf("删除后视图应不存在: %d", got)
	}
}
