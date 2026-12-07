package services

import (
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
)

// keepAllColumns 构造"保留现有全部列、不做改动"的重设计规格。
func keepAllColumns(t *testing.T, svc *SchemaService, conn, table string) domain.TableRedesign {
	t.Helper()
	cols, err := svc.GetTableColumns(conn, table)
	if err != nil {
		t.Fatalf("读取 %s 的列失败: %v", table, err)
	}
	rd := domain.TableRedesign{Table: table}
	for _, c := range cols {
		rc := domain.RedesignColumn{Name: c.Name, Type: c.Type, NotNull: c.NotNull, PrimaryKey: c.PrimaryKey}
		if d, ok := c.DefaultValue.(string); ok {
			rc.Default = d
		}
		rd.Columns = append(rd.Columns, rc)
	}
	return rd
}

// 回归（P3-30）：约束上的 ON CONFLICT 冲突解决方式与外键上的 DEFERRABLE 不记录在任何
// 系统表里（table_info / index_list / foreign_key_list 都没有），重建必然悄悄丢掉：
// 插入冲突时本该 REPLACE 的变成报错，本该延迟到提交才检查的外键变成立即检查。
// 与 CHECK / 列级 COLLATE 一样在预览期阻断，而不是重建后约束语义变了却不自知。
func TestRedesignBlocksUnrecoverableClauses(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	for _, c := range []struct{ table, ddl, clause string }{
		{"t1", `CREATE TABLE t1 (id INTEGER PRIMARY KEY ON CONFLICT REPLACE, v TEXT)`, "ON CONFLICT"},
		{"t2", `CREATE TABLE t2 (id INTEGER, v TEXT UNIQUE ON CONFLICT IGNORE)`, "ON CONFLICT"},
		{"t3", `CREATE TABLE t3 (id INTEGER, v TEXT NOT NULL ON CONFLICT FAIL)`, "ON CONFLICT"},
		{"t4", `CREATE TABLE t4 (id INTEGER PRIMARY KEY, uid INTEGER REFERENCES users(id) DEFERRABLE INITIALLY DEFERRED)`, "DEFERRABLE"},
	} {
		if _, err := db.Exec(c.ddl); err != nil {
			t.Fatalf("建表失败: %v", err)
		}
		preview, err := svc.PreviewTableRedesign(conn, keepAllColumns(t, svc, conn, c.table))
		if err != nil || preview.Blocked == "" || !strings.Contains(preview.Blocked, c.clause) {
			t.Errorf("%s：含 %s 的表应在预览期阻断: blocked=%q err=%v", c.table, c.clause, preview.Blocked, err)
		}
	}

	// 不丢东西的写法不阻断：默认的 NOT DEFERRABLE、列名/默认值/注释里出现这些词
	for _, c := range []struct{ table, ddl string }{
		{"t5", `CREATE TABLE t5 (id INTEGER PRIMARY KEY, uid INTEGER REFERENCES users(id) NOT DEFERRABLE INITIALLY IMMEDIATE)`},
		{"t6", "CREATE TABLE t6 (id INTEGER PRIMARY KEY, \"on conflict\" TEXT DEFAULT 'DEFERRABLE', " +
			"d INT /* ON CONFLICT DEFERRABLE */, e TEXT DEFAULT 'x' -- ON CONFLICT\n)"},
	} {
		if _, err := db.Exec(c.ddl); err != nil {
			t.Fatalf("建表失败: %v", err)
		}
		preview, err := svc.PreviewTableRedesign(conn, keepAllColumns(t, svc, conn, c.table))
		if err != nil || preview.Blocked != "" {
			t.Errorf("%s：这些写法重建不丢信息，不应阻断: blocked=%q err=%v", c.table, preview.Blocked, err)
		}
	}
}

// 回归（P3-30）：主键带 DESC 时 table_info 不记录排序方向，重建成 ASC 会改变语义
// （INTEGER PRIMARY KEY DESC 不是 rowid 别名，取号规则不同）。第一批已阻断，这里补回归。
func TestRedesignBlocksDescPrimaryKey(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE TABLE tdesc (id INTEGER PRIMARY KEY DESC, v TEXT)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	preview, err := svc.PreviewTableRedesign(conn, keepAllColumns(t, svc, conn, "tdesc"))
	if err != nil || preview.Blocked == "" || !strings.Contains(preview.Blocked, "DESC") {
		t.Fatalf("主键带 DESC 的表应在预览期阻断: blocked=%q err=%v", preview.Blocked, err)
	}
}

// 回归（P3-30）：删除全部旧列、只留新增列时，拷数据语句是 INSERT … DEFAULT VALUES，
// 不管原表有多少行都只生成一行默认值。删列不删行：原表 N 行，新表应是 N 行默认值。
// 普通 rowid 表已由"隐式 rowid 原样保留"顺带覆盖；新增列带 INTEGER PRIMARY KEY
// （rowid 别名）时 rowid 无从保留，仍会掉进这条错路。
func TestRedesignAllColumnsReplaced(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE TABLE swap (a TEXT, b INT);
		INSERT INTO swap VALUES ('x', 1), ('y', 2), ('z', 3);
		CREATE TABLE swap0 (a TEXT);
		CREATE TABLE swap2 (a TEXT, b INT);
		INSERT INTO swap2 VALUES ('x', 1), ('y', 2), ('z', 3);
		CREATE TABLE wr (a TEXT, b TEXT, PRIMARY KEY (a)) WITHOUT ROWID`); err != nil {
		t.Fatalf("准备失败: %v", err)
	}

	// 删除全部旧列，换成两个新增列（一个带默认值，一个可空）
	replace := func(table string, newCols ...domain.RedesignColumn) domain.TableRedesign {
		rd := domain.TableRedesign{Table: table}
		cols, err := svc.GetTableColumns(conn, table)
		if err != nil {
			t.Fatalf("读取 %s 的列失败: %v", table, err)
		}
		for _, c := range cols {
			rd.Columns = append(rd.Columns, domain.RedesignColumn{Name: c.Name, Drop: true})
		}
		rd.Columns = append(rd.Columns, newCols...)
		return rd
	}

	rd := replace("swap",
		domain.RedesignColumn{NewName: "tag", Type: "TEXT", Default: "'new'"},
		domain.RedesignColumn{NewName: "n", Type: "INTEGER"})
	preview, err := svc.PreviewTableRedesign(conn, rd)
	if err != nil || preview.Blocked != "" {
		t.Fatalf("不应阻断: blocked=%q err=%v", preview.Blocked, err)
	}
	if joined := strings.Join(preview.SQL, "\n"); !strings.Contains(joined, `(rowid) SELECT rowid FROM "swap"`) ||
		strings.Contains(joined, "DEFAULT VALUES") {
		t.Fatalf("拷数据应按原表行数生成默认值行: %v", preview.SQL)
	}
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	var n, lo, hi int
	if err := db.QueryRow(`SELECT COUNT(*), SUM(tag <> 'new' OR n IS NOT NULL) FROM swap`).Scan(&n, &lo); err != nil || n != 3 || lo != 0 {
		t.Fatalf("原表 3 行，新表应是 3 行默认值: n=%d bad=%d err=%v", n, lo, err)
	}

	// 新增列带 INTEGER PRIMARY KEY（rowid 别名）时旧逻辑走 INSERT … DEFAULT VALUES，
	// 原表 3 行只生成 1 行；应同样逐行生成，主键取原 rowid
	rd = replace("swap2", domain.RedesignColumn{NewName: "id", Type: "INTEGER", PrimaryKey: true})
	preview, err = svc.PreviewTableRedesign(conn, rd)
	if err != nil || preview.Blocked != "" {
		t.Fatalf("不应阻断: blocked=%q err=%v", preview.Blocked, err)
	}
	if strings.Contains(strings.Join(preview.SQL, "\n"), "DEFAULT VALUES") {
		t.Fatalf("不应只生成一行默认值: %v", preview.SQL)
	}
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*), MIN(id), MAX(id) FROM swap2`).Scan(&n, &lo, &hi); err != nil || n != 3 || lo != 1 || hi != 3 {
		t.Fatalf("原表 3 行，新表应是 3 行且主键沿用原 rowid（1..3）: n=%d min=%d max=%d err=%v", n, lo, hi, err)
	}

	// 原表为空：新表也应为空（旧逻辑会凭空多出一行）
	rd = replace("swap0", domain.RedesignColumn{NewName: "tag", Type: "TEXT", Default: "'new'"})
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM swap0`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("空表替换全部列后应仍为空: n=%d err=%v", n, err)
	}

	// 没有 rowid 可列（WITHOUT ROWID 表）、或新增列占用了 rowid 的名字：生成不了默认值行，
	// 预览期阻断而不是只留一行
	for _, c := range []struct {
		table, want string
		newCols     []domain.RedesignColumn
	}{
		{"wr", "WITHOUT ROWID", []domain.RedesignColumn{{NewName: "k", Type: "TEXT", PrimaryKey: true}}},
		{"swap", "rowid", []domain.RedesignColumn{{NewName: "rowid", Type: "TEXT", PrimaryKey: true}}},
	} {
		preview, err := svc.PreviewTableRedesign(conn, replace(c.table, c.newCols...))
		if err != nil || preview.Blocked == "" || !strings.Contains(preview.Blocked, c.want) {
			t.Errorf("%s：应在预览期阻断（%s）: blocked=%q err=%v", c.table, c.want, preview.Blocked, err)
		}
	}
}
