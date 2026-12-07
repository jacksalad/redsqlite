package services

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/repository"
)

// newRedesignStore 构造带索引/触发器/外键的测试库，返回服务、连接 ID 与底层 DB。
func newRedesignStore(t *testing.T) (*SchemaService, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "redesign.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	store := repository.NewStore()
	info, err := store.Open(path, false, false)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	conn := info.ConnID
	t.Cleanup(func() { _ = store.Close() })

	db, _ := store.DB(conn)
	schema := `
	CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, score REAL);
	CREATE TABLE orders (id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users(id), amount REAL);
	CREATE TABLE logs (msg TEXT);
	CREATE INDEX idx_users_name ON users(name);
	CREATE TRIGGER trg_order_log AFTER INSERT ON orders BEGIN INSERT INTO logs(msg) VALUES ('new'); END;
	INSERT INTO users VALUES (1, '张三', 90), (2, '李四', 80);
	INSERT INTO orders VALUES (10, 1, 5.5), (11, 2, 3.0);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("初始化测试库失败: %v", err)
	}
	return NewSchemaService(store, testTasks()), conn
}

func TestRedesignBasicTransform(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)

	rd := domain.TableRedesign{
		Table: "users",
		Columns: []domain.RedesignColumn{
			{Name: "name", Type: "TEXT", NotNull: true},
			{Name: "score", NewName: "points", Type: "REAL"},
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
		},
	}
	preview, err := svc.PreviewTableRedesign(conn, rd)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if preview.Blocked != "" {
		t.Fatalf("不应阻断: %s", preview.Blocked)
	}
	if len(preview.SQL) < 5 {
		t.Fatalf("语句数不足（应含建表/拷贝/删表/改名/重建索引）: %d", len(preview.SQL))
	}

	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}

	// 列顺序与改名生效
	cols, err := svc.GetTableColumns(conn, "users")
	if err != nil {
		t.Fatalf("查询列失败: %v", err)
	}
	if len(cols) != 3 || cols[0].Name != "name" || cols[1].Name != "points" || cols[2].Name != "id" {
		t.Fatalf("列顺序/改名不符: %+v", cols)
	}
	// 数据保全
	var name string
	var score float64
	if err := db.QueryRow(`SELECT name, points FROM users WHERE id = 1`).Scan(&name, &score); err != nil || name != "张三" || score != 90 {
		t.Fatalf("数据未保全: %v %q %v", err, name, score)
	}
	// 索引重建
	var idxCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_users_name'`).Scan(&idxCount); err != nil || idxCount != 1 {
		t.Fatalf("索引未重建: %v %d", err, idxCount)
	}
	// orders 的外键仍指向 users，触发器仍工作
	if _, err := db.Exec(`INSERT INTO orders VALUES (12, 1, 1.0)`); err != nil {
		t.Fatalf("重建后插入失败: %v", err)
	}
	var triggerMsgs int
	if err := db.QueryRow(`SELECT COUNT(*) FROM logs WHERE msg='new'`).Scan(&triggerMsgs); err != nil || triggerMsgs == 0 {
		t.Fatalf("触发器未随重建恢复: %v %d", err, triggerMsgs)
	}
}

func TestRedesignAddColumnWithFK(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)

	rd := domain.TableRedesign{
		Table: "logs",
		Columns: []domain.RedesignColumn{
			{Name: "msg", Type: "TEXT"},
			{Name: "", NewName: "user_id", Type: "INTEGER", NotNull: true, Default: "1"},
		},
		AddForeignKeys: []domain.ForeignKeySpec{
			{Column: "user_id", RefTable: "users", RefColumn: "id"},
		},
	}
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}

	fks, err := svc.GetTableForeignKeys(conn, "logs")
	if err != nil || len(fks) != 1 || fks[0].Column != "user_id" {
		t.Fatalf("新增外键未生效: %v %+v", err, fks)
	}
	// 既有行按默认值填充
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM logs WHERE user_id = 1`).Scan(&n); err != nil || n == 0 {
		t.Fatalf("新增列默认值未回填: %v %d", err, n)
	}
	// 外键强制生效（DSN 默认 foreign_keys=1）
	if _, err := db.Exec(`INSERT INTO logs (msg, user_id) VALUES ('x', 999)`); err == nil {
		t.Fatal("违反外键的插入应失败")
	}
}

func TestRedesignDropColumnAndRenameTable(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)

	rd := domain.TableRedesign{
		Table: "users",
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "name", Type: "TEXT", NotNull: true},
			{Name: "score", Drop: true},
		},
	}
	// users 被 orders 外键引用：删除 score 不影响
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("删列后数据不符: %v %d", err, n)
	}
	var cols []string
	rows, _ := db.Query(`SELECT name FROM pragma_table_info('users') ORDER BY cid`)
	for rows.Next() {
		var c string
		_ = rows.Scan(&c)
		cols = append(cols, c)
	}
	rows.Close()
	if len(cols) != 2 {
		t.Fatalf("应只剩 2 列: %v", cols)
	}

	// 被外键引用的表重命名 → 阻断
	p, err := svc.PreviewTableRedesign(conn, domain.TableRedesign{
		Table:    "users",
		NewTable: "members",
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "name", Type: "TEXT", NotNull: true},
		},
	})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if !strings.Contains(p.Blocked, "外键") {
		t.Fatalf("被外键引用的表重命名应阻断: %q", p.Blocked)
	}

	// 无引用表的纯重命名成功（free 无索引/触发器/外键/视图引用）
	if _, err := db.Exec(`CREATE TABLE free (a TEXT)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if err := svc.ApplyTableRedesign(conn, domain.TableRedesign{
		Table:    "free",
		NewTable: "freed",
		Columns:  []domain.RedesignColumn{{Name: "a", Type: "TEXT"}},
	}); err != nil {
		t.Fatalf("纯重命名失败: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM freed`).Scan(&n); err != nil {
		t.Fatalf("重命名后表应可用: %v", err)
	}
}

func TestRedesignBlockedCases(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)

	// CHECK 约束
	if _, err := db.Exec(`CREATE TABLE checked (a INTEGER CHECK (a > 0))`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	p, err := svc.PreviewTableRedesign(conn, domain.TableRedesign{
		Table:   "checked",
		Columns: []domain.RedesignColumn{{Name: "a", Type: "INTEGER"}},
	})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if !strings.Contains(p.Blocked, "CHECK") {
		t.Fatalf("CHECK 表应阻断: %q", p.Blocked)
	}

	// 生成列
	if _, err := db.Exec(`CREATE TABLE gen (a INTEGER, b AS (a * 2))`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	p, _ = svc.PreviewTableRedesign(conn, domain.TableRedesign{
		Table:   "gen",
		Columns: []domain.RedesignColumn{{Name: "a", Type: "INTEGER"}, {Name: "b", Type: ""}},
	})
	if !strings.Contains(p.Blocked, "生成列") {
		t.Fatalf("生成列表应阻断: %q", p.Blocked)
	}

	// 触发器引用删除列
	if _, err := db.Exec(`CREATE TRIGGER trg_amt AFTER UPDATE OF amount ON orders BEGIN SELECT 1; END;`); err != nil {
		t.Fatalf("建触发器失败: %v", err)
	}
	p, _ = svc.PreviewTableRedesign(conn, domain.TableRedesign{
		Table: "orders",
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "user_id", Type: "INTEGER"},
			{Name: "amount", Drop: true},
		},
	})
	if !strings.Contains(p.Blocked, "触发器") {
		t.Fatalf("触发器引用删除列应阻断: %q", p.Blocked)
	}

	// 清单不全
	p, _ = svc.PreviewTableRedesign(conn, domain.TableRedesign{
		Table:   "users",
		Columns: []domain.RedesignColumn{{Name: "id", Type: "INTEGER", PrimaryKey: true}},
	})
	if !strings.Contains(p.Blocked, "覆盖全部") {
		t.Fatalf("清单不全应阻断: %q", p.Blocked)
	}
}

// 部分索引/表达式索引按原文重建（ON 子句指向旧表名），表重命名后旧表名
// 不复存在、重建必然失败——必须在预览期阻断而不是执行中途回滚。
func TestRedesignRenameWithPartialIndexBlocked(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE TABLE pi (id INTEGER PRIMARY KEY, v TEXT);
		CREATE INDEX idx_pi_v ON pi(v) WHERE v IS NOT NULL;
		CREATE INDEX idx_pi_expr ON pi(lower(v))`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	cols := []domain.RedesignColumn{
		{Name: "id", Type: "INTEGER", PrimaryKey: true},
		{Name: "v", Type: "TEXT"},
	}

	// 不重命名：部分/表达式索引按原文重建，预览通过
	p, err := svc.PreviewTableRedesign(conn, domain.TableRedesign{Table: "pi", Columns: cols})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked != "" {
		t.Fatalf("不重命名不应阻断: %s", p.Blocked)
	}

	// 重命名：预检阻断并点名索引
	p, err = svc.PreviewTableRedesign(conn, domain.TableRedesign{Table: "pi", NewTable: "pi2", Columns: cols})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if !strings.Contains(p.Blocked, "idx_pi_") || !strings.Contains(p.Blocked, "重命名") {
		t.Fatalf("重命名应阻断部分/表达式索引重建: %q", p.Blocked)
	}
}

func TestRedesignRollbackOnNotNullViolation(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)

	if _, err := db.Exec(`INSERT INTO logs VALUES (NULL)`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	before := countVia(t, db, `SELECT COUNT(*) FROM logs`)

	err := svc.ApplyTableRedesign(conn, domain.TableRedesign{
		Table: "logs",
		Columns: []domain.RedesignColumn{
			{Name: "msg", Type: "TEXT", NotNull: true},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "回滚") {
		t.Fatalf("NOT NULL 违例应失败并回滚: %v", err)
	}
	after := countVia(t, db, `SELECT COUNT(*) FROM logs`)
	if before != after {
		t.Fatalf("回滚后数据应保持: %d -> %d", before, after)
	}
	// 原表结构未变（仍可插入 NULL）
	if _, err := db.Exec(`INSERT INTO logs VALUES (NULL)`); err != nil {
		t.Fatalf("回滚后原表应保持原结构: %v", err)
	}
}

func TestRedesignRollbackOnForeignKeyCheck(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)

	before := countVia(t, db, `SELECT COUNT(*) FROM logs`)
	err := svc.ApplyTableRedesign(conn, domain.TableRedesign{
		Table: "logs",
		Columns: []domain.RedesignColumn{
			{Name: "msg", Type: "TEXT"},
			{Name: "", NewName: "user_id", Type: "INTEGER", NotNull: true, Default: "999"}, // users 无 id=999
		},
		AddForeignKeys: []domain.ForeignKeySpec{
			{Column: "user_id", RefTable: "users", RefColumn: "id"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "外键检查") {
		t.Fatalf("外键违例应失败并回滚: %v", err)
	}
	if countVia(t, db, `SELECT COUNT(*) FROM logs`) != before {
		t.Fatal("回滚后数据应保持")
	}
	// 外键开关恢复为开
	repo := repository.NewSchemaRepository(svc.store, conn)
	if !repo.ForeignKeysEnabled() {
		t.Fatal("外键开关应恢复为开启")
	}
}

func countVia(t *testing.T, db *sql.DB, sqlText string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(sqlText).Scan(&n); err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	return n
}

// TestRedesignCompositeForeignKey V3.0：复合外键的表重建。
// 不涉改名/删列时按 (id,seq) 聚合重建表级 FOREIGN KEY；
// 删除/改名复合外键列仍阻断并给中文原因。
func TestRedesignCompositeForeignKey(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	schema := `
	CREATE TABLE pairs (a TEXT NOT NULL, b TEXT NOT NULL, PRIMARY KEY (a, b));
	CREATE TABLE items (
		id INTEGER PRIMARY KEY,
		pa TEXT NOT NULL,
		pb TEXT NOT NULL,
		FOREIGN KEY (pa, pb) REFERENCES pairs (a, b) ON DELETE CASCADE
	);
	INSERT INTO pairs VALUES ('x', '1'), ('y', '2');
	INSERT INTO items VALUES (1, 'x', '1'), (2, 'y', '2');
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}

	// ① 不动外键列：重建成功且复合外键按列序还原
	rd := domain.TableRedesign{
		Table: "items",
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "pa", Type: "TEXT", NotNull: true},
			{Name: "pb", Type: "TEXT", NotNull: true},
		},
	}
	preview, err := svc.PreviewTableRedesign(conn, rd)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if preview.Blocked != "" {
		t.Fatalf("复合外键重建不应阻断: %s", preview.Blocked)
	}
	joined := strings.Join(preview.SQL, "\n")
	if !strings.Contains(joined, `FOREIGN KEY ("pa", "pb") REFERENCES "pairs" ("a", "b") ON DELETE CASCADE`) {
		t.Fatalf("复合外键 DDL 不符:\n%s", joined)
	}
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("数据丢失: %d %v", n, err)
	}
	// 外键仍生效（foreign_keys=ON 下插入违规行应失败）
	if _, err := db.Exec(`INSERT INTO items VALUES (3, 'no', 'such')`); err == nil {
		t.Fatal("复合外键约束应仍然生效")
	}

	// ② 删除复合外键列 → 阻断
	dropRd := domain.TableRedesign{
		Table: "items",
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "pa", Type: "TEXT", NotNull: true},
			{Name: "pb", Type: "TEXT", NotNull: true, Drop: true},
		},
	}
	p, err := svc.PreviewTableRedesign(conn, dropRd)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked == "" || !strings.Contains(p.Blocked, "复合外键") || !strings.Contains(p.Blocked, "pb") {
		t.Fatalf("删复合外键列应阻断: %q", p.Blocked)
	}

	// ③ 改名复合外键列 → 阻断
	renameRd := domain.TableRedesign{
		Table: "items",
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "pa", NewName: "part_a", Type: "TEXT", NotNull: true},
			{Name: "pb", Type: "TEXT", NotNull: true},
		},
	}
	p, err = svc.PreviewTableRedesign(conn, renameRd)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked == "" || !strings.Contains(p.Blocked, "复合外键") || !strings.Contains(p.Blocked, "pa") {
		t.Fatalf("改名复合外键列应阻断: %q", p.Blocked)
	}
}

// mirrorRedesign 与前端 RedesignModal 的回填逻辑一致，
// 构造"用户未做任何修改"的重设计请求（类型/非空/主键/默认值）。
func mirrorRedesign(t *testing.T, svc *SchemaService, conn, table string) domain.TableRedesign {
	t.Helper()
	cols, err := svc.GetTableColumns(conn, table)
	if err != nil {
		t.Fatalf("读取 %s 字段失败: %v", table, err)
	}
	rd := domain.TableRedesign{Table: table}
	for _, c := range cols {
		def, isExpr := "", false
		if c.DefaultValue != nil {
			def = strings.TrimSpace(fmt.Sprint(c.DefaultValue))
			lower := strings.ToLower(def)
			isLiteral := strings.HasPrefix(def, "'") || (def[0] >= '0' && def[0] <= '9') || def[0] == '-' ||
				strings.HasPrefix(lower, "0x") || strings.HasPrefix(lower, "x'")
			isExpr = !isLiteral
		}
		rd.Columns = append(rd.Columns, domain.RedesignColumn{
			Name: c.Name, Type: c.Type, NotNull: c.NotNull, PrimaryKey: c.PrimaryKey,
			Default: def, DefaultIsExpression: isExpr,
		})
	}
	return rd
}

// describeColumns 输出字段的 名称:类型 [NOT NULL] [PK]，用于重建前后比对。
func describeColumns(t *testing.T, svc *SchemaService, conn, table string) string {
	t.Helper()
	cols, err := svc.GetTableColumns(conn, table)
	if err != nil {
		t.Fatalf("读取 %s 字段失败: %v", table, err)
	}
	var sb strings.Builder
	for _, c := range cols {
		sb.WriteString(fmt.Sprintf("%s:%s", c.Name, c.Type))
		if c.NotNull {
			sb.WriteString(" NOT NULL")
		}
		if c.PrimaryKey {
			sb.WriteString(" PK")
		}
		sb.WriteString(" | ")
	}
	return sb.String()
}

// "不做任何修改"的重建必须无损：主键、NOT NULL、默认值都要原样保留。
// 回归：单列非 INTEGER 主键被丢弃、主键列 NOT NULL 丢失、全部默认值被抹掉。
func TestRedesignNoChangeIsLossless(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	schema := `
		CREATE TABLE pk_text (id TEXT NOT NULL PRIMARY KEY, v TEXT NOT NULL);
		CREATE TABLE pk_code (code TEXT PRIMARY KEY, v TEXT);
		CREATE TABLE pk_bigint (id BIGINT PRIMARY KEY, v TEXT);
		CREATE TABLE defaults (
			a INTEGER DEFAULT 42, b INTEGER DEFAULT -7, c REAL DEFAULT 1.5, d TEXT DEFAULT 'x''y',
			e BLOB DEFAULT x'00ff', f TEXT DEFAULT CURRENT_TIMESTAMP, g REAL DEFAULT (round(9.0/4, 2)),
			h INTEGER DEFAULT TRUE, i TEXT DEFAULT NULL);
		INSERT INTO pk_text VALUES ('a', 'x'), ('b', 'y');
		INSERT INTO pk_code VALUES ('a', 'x');
		INSERT INTO pk_bigint VALUES (100, 'x');
		INSERT INTO defaults DEFAULT VALUES;
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	// 默认值行按语义比对（表达式默认值重建后会多一层括号，文本不必逐字相同）
	readDefaults := func() string {
		var s string
		err := db.QueryRow(`SELECT quote(a)||'|'||quote(b)||'|'||quote(c)||'|'||quote(d)||'|'||quote(e)||
			'|'||typeof(f)||'|'||quote(g)||'|'||quote(h)||'|'||quote(i)
			FROM defaults ORDER BY rowid DESC LIMIT 1`).Scan(&s)
		if err != nil {
			t.Fatalf("读取默认值行失败: %v", err)
		}
		return s
	}
	defaultsBefore := readDefaults()

	for _, tbl := range []string{"pk_text", "pk_code", "pk_bigint", "defaults"} {
		before := describeColumns(t, svc, conn, tbl)
		rd := mirrorRedesign(t, svc, conn, tbl)
		preview, err := svc.PreviewTableRedesign(conn, rd)
		if err != nil || preview.Blocked != "" {
			t.Fatalf("%s 预览失败: blocked=%q err=%v", tbl, preview.Blocked, err)
		}
		if err := svc.ApplyTableRedesign(conn, rd); err != nil {
			t.Fatalf("%s 重建失败: %v", tbl, err)
		}
		if after := describeColumns(t, svc, conn, tbl); after != before {
			t.Errorf("%s 重建前后字段不一致\n前: %s\n后: %s", tbl, before, after)
		}
	}

	if _, err := db.Exec(`INSERT INTO defaults DEFAULT VALUES`); err != nil {
		t.Fatalf("默认值插入失败: %v", err)
	}
	if after := readDefaults(); after != defaultsBefore {
		t.Errorf("重建后默认值丢失\n前: %s\n后: %s", defaultsBefore, after)
	}

	// 约束语义：主键唯一性、显式 NOT NULL 都必须仍然生效
	for _, c := range []struct{ name, sqlText string }{
		{"TEXT 主键重复", `INSERT INTO pk_text VALUES ('a', 'dup')`},
		{"TEXT 主键 NULL", `INSERT INTO pk_text VALUES (NULL, 'null')`},
		{"可空 TEXT 主键重复", `INSERT INTO pk_code VALUES ('a', 'dup')`},
		{"BIGINT 主键重复", `INSERT INTO pk_bigint VALUES (100, 'dup')`},
	} {
		if _, err := db.Exec(c.sqlText); err == nil {
			t.Errorf("%s 应被拒绝", c.name)
		}
	}
	for tbl, want := range map[string]int{"pk_text": 2, "pk_code": 1, "pk_bigint": 1, "defaults": 2} {
		if n := countVia(t, db, `SELECT COUNT(*) FROM `+tbl); n != want {
			t.Errorf("%s 行数 = %d，期望 %d", tbl, n, want)
		}
	}
}

// 新建表设计器：单列非 INTEGER 主键必须真正建成主键（回归：主键被静默丢弃）。
func TestCreateTableSingleNonIntegerPK(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	for _, ty := range []string{"TEXT", "BIGINT", "INT", "BLOB"} {
		table := "k_" + strings.ToLower(ty)
		spec := domain.CreateTableSpec{
			Table: table,
			Columns: []domain.ColumnSpec{
				{Name: "id", Type: ty, PrimaryKey: true, NotNull: true},
				{Name: "v", Type: "TEXT"},
			},
		}
		if _, err := svc.ApplyCreateTable(conn, spec); err != nil {
			t.Fatalf("%s: 新建表失败: %v", ty, err)
		}
		cols, err := svc.GetTableColumns(conn, table)
		if err != nil || len(cols) != 2 || !cols[0].PrimaryKey || !cols[0].NotNull {
			t.Fatalf("%s: 主键/非空未生效: %+v err=%v", ty, cols, err)
		}
		if _, err := db.Exec(`INSERT INTO ` + table + ` VALUES ('same', 'a')`); err != nil {
			t.Fatalf("%s: 首行插入失败: %v", ty, err)
		}
		if _, err := db.Exec(`INSERT INTO ` + table + ` VALUES ('same', 'b')`); err == nil {
			t.Errorf("%s 主键: 重复值应被拒绝", ty)
		}
		if _, err := db.Exec(`INSERT INTO ` + table + ` VALUES (NULL, 'c')`); err == nil {
			t.Errorf("%s 主键: NULL 应被拒绝", ty)
		}
	}
}

// ddlOf 返回对象在 sqlite_master 中的建对象语句原文（空白折叠为单空格）。
func ddlOf(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	var ddl sql.NullString
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE name = ?`, name).Scan(&ddl); err != nil {
		t.Fatalf("读取 %s 的 DDL 失败: %v", name, err)
	}
	return strings.Join(strings.Fields(ddl.String), " ")
}

// indexKeyInfo 输出索引键列的 名称:降序:排序规则（按列序），用于比对每列选项。
func indexKeyInfo(t *testing.T, db *sql.DB, index string) string {
	t.Helper()
	rows, err := db.Query(`SELECT name, desc, coll FROM pragma_index_xinfo(?) WHERE key = 1 ORDER BY seqno`, index)
	if err != nil {
		t.Fatalf("读取索引 %s 失败: %v", index, err)
	}
	defer rows.Close()
	var parts []string
	for rows.Next() {
		var name string
		var desc int
		var coll sql.NullString
		if err := rows.Scan(&name, &desc, &coll); err != nil {
			t.Fatalf("读取索引 %s 列失败: %v", index, err)
		}
		parts = append(parts, fmt.Sprintf("%s:%d:%s", name, desc, coll.String))
	}
	return strings.Join(parts, ",")
}

// 回归：普通索引按列名重生成时丢掉了每列的 COLLATE / DESC——
// a COLLATE NOCASE DESC 重建后变成裸列索引，大小写不敏感查询从此用不上它。
func TestRedesignPreservesIndexColumnOptions(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	schema := `
		CREATE TABLE names (id INTEGER PRIMARY KEY, a TEXT, b INT);
		CREATE INDEX i_ab ON names(a COLLATE NOCASE DESC, b DESC);
		CREATE TABLE uniq (id INTEGER PRIMARY KEY, name TEXT, UNIQUE (name COLLATE NOCASE));
		INSERT INTO uniq VALUES (1, 'abc');
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	rebuild := func(rd domain.TableRedesign) {
		t.Helper()
		if err := svc.ApplyTableRedesign(conn, rd); err != nil {
			t.Fatalf("重建 %s 失败: %v", rd.Table, err)
		}
	}
	const keyInfo = "a:1:NOCASE,b:1:BINARY"

	// ① 不动列、不改表名：索引按原文重建
	orig := ddlOf(t, db, "i_ab")
	rebuild(mirrorRedesign(t, svc, conn, "names"))
	if got := ddlOf(t, db, "i_ab"); got != orig {
		t.Errorf("未改动时索引应按原文重建\n前: %s\n后: %s", orig, got)
	}
	if got := indexKeyInfo(t, db, "i_ab"); got != keyInfo {
		t.Errorf("索引列选项改变: %s，期望 %s", got, keyInfo)
	}

	// ② 改列名：索引按新列名重生成，COLLATE / DESC 必须跟着保留
	rd := mirrorRedesign(t, svc, conn, "names")
	rd.Columns[1].NewName = "title"
	rebuild(rd)
	if got, want := indexKeyInfo(t, db, "i_ab"), "title:1:NOCASE,b:1:BINARY"; got != want {
		t.Errorf("改列名后索引列选项丢失: %s，期望 %s", got, want)
	}

	// ③ 改表名：索引落到新表上，选项不变
	rd = mirrorRedesign(t, svc, conn, "names")
	rd.NewTable = "people"
	rebuild(rd)
	if !strings.Contains(ddlOf(t, db, "i_ab"), `ON "people" (`) {
		t.Errorf("改表名后索引应指向新表: %s", ddlOf(t, db, "i_ab"))
	}
	if got, want := indexKeyInfo(t, db, "i_ab"), "title:1:NOCASE,b:1:BINARY"; got != want {
		t.Errorf("改表名后索引列选项丢失: %s，期望 %s", got, want)
	}

	// ④ 带 COLLATE 的表级 UNIQUE 约束（自动索引）：重建为命名唯一索引后语义不变
	rebuild(mirrorRedesign(t, svc, conn, "uniq"))
	var uniqIndex string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'uniq' AND sql IS NOT NULL`).Scan(&uniqIndex); err != nil {
		t.Fatalf("未找到重建出的唯一索引: %v", err)
	}
	if got, want := indexKeyInfo(t, db, uniqIndex), "name:0:NOCASE"; got != want {
		t.Errorf("唯一约束的 COLLATE 丢失: %s，期望 %s", got, want)
	}
	if _, err := db.Exec(`INSERT INTO uniq VALUES (2, 'ABC')`); err == nil {
		t.Errorf("NOCASE 唯一约束应拒绝 abc 与 ABC 共存")
	}
}

// 表级 UNIQUE (...) 内的 COLLATE 可由索引元数据还原 → 放行；
// 其余位置的 COLLATE（列级 / 表级主键）重建必然丢失 → 必须识别出来。
func TestCollateOutsideTableUnique(t *testing.T) {
	cases := []struct {
		name string
		ddl  string
		want bool
	}{
		{"列级 COLLATE", `CREATE TABLE t (a TEXT COLLATE NOCASE)`, true},
		{"列级 COLLATE 与其他约束混写", `CREATE TABLE t (a TEXT, b TEXT COLLATE RTRIM NOT NULL)`, true},
		{"列级 UNIQUE 与列级 COLLATE", `CREATE TABLE t (a TEXT COLLATE NOCASE UNIQUE)`, true},
		{"表级主键带 COLLATE", `CREATE TABLE t (a TEXT, PRIMARY KEY (a COLLATE NOCASE))`, true},
		{"表级 UNIQUE 与列级 COLLATE 并存", `CREATE TABLE t (a TEXT, UNIQUE (a COLLATE NOCASE), b TEXT COLLATE NOCASE)`, true},
		{"列级 UNIQUE 后接带括号的类型", `CREATE TABLE t (a TEXT UNIQUE, b NUMERIC(10, 2) COLLATE NOCASE)`, true},
		{"表级 UNIQUE", `CREATE TABLE t (a TEXT, UNIQUE (a COLLATE NOCASE))`, false},
		{"小写无空格", `create table t (a text, unique(a collate nocase desc, b))`, false},
		{"多个表级 UNIQUE", `CREATE TABLE t (a TEXT, b TEXT, UNIQUE (a COLLATE NOCASE), UNIQUE (b COLLATE RTRIM))`, false},
		{"方括号标识符", `CREATE TABLE t ([a] TEXT, UNIQUE ([a] COLLATE NOCASE))`, false},
		{"引号标识符内含关键字", `CREATE TABLE t ("collate" TEXT)`, false},
		{"字符串默认值内含关键字", `CREATE TABLE t (a TEXT DEFAULT 'COLLATE')`, false},
		{"注释内含关键字", "CREATE TABLE t (a TEXT /* COLLATE */, UNIQUE (a COLLATE NOCASE)) -- COLLATE\n", false},
		{"无 COLLATE", `CREATE TABLE t (a NUMERIC(10, 2), UNIQUE (a))`, false},
	}
	for _, tc := range cases {
		if got := collateOutsideTableUnique(tc.ddl); got != tc.want {
			t.Errorf("%s: collateOutsideTableUnique = %v，期望 %v\n%s", tc.name, got, tc.want, tc.ddl)
		}
	}
}

// 主键列的 DESC 无法经建表规格表达，丢失会改变索引扫描方向 → 预览期保守阻断。
func TestRedesignBlockedOnDescendingPrimaryKey(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE TABLE pkdesc (code TEXT, PRIMARY KEY (code DESC))`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	p, err := svc.PreviewTableRedesign(conn, domain.TableRedesign{
		Table:   "pkdesc",
		Columns: []domain.RedesignColumn{{Name: "code", Type: "TEXT", PrimaryKey: true}},
	})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if !strings.Contains(p.Blocked, "DESC") {
		t.Fatalf("主键带 DESC 应阻断: %q", p.Blocked)
	}
}

// 回归：STRICT 表重建后丢掉 STRICT 选项，悄悄放宽成普通表。
func TestRedesignPreservesStrict(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`
		CREATE TABLE strict_t (id INTEGER PRIMARY KEY, qty INT NOT NULL, name TEXT NOT NULL) STRICT;
		INSERT INTO strict_t VALUES (1, 7, 'a');
		CREATE TABLE strict_wr (k TEXT PRIMARY KEY, v REAL) STRICT, WITHOUT ROWID;
		INSERT INTO strict_wr VALUES ('k', 1.5);`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	rebuild := func(rd domain.TableRedesign) {
		t.Helper()
		if err := svc.ApplyTableRedesign(conn, rd); err != nil {
			t.Fatalf("重建 %s 失败: %v", rd.Table, err)
		}
	}

	// 不动结构：仍是 STRICT，类型约束照旧生效
	rebuild(mirrorRedesign(t, svc, conn, "strict_t"))
	if ddl := strings.ToUpper(ddlOf(t, db, "strict_t")); !strings.HasSuffix(ddl, "STRICT") {
		t.Errorf("重建后丢失 STRICT: %s", ddl)
	}
	if _, err := db.Exec(`INSERT INTO strict_t (id, qty, name) VALUES (2, 'abc', 'b')`); err == nil {
		t.Errorf("STRICT 表应拒绝把 TEXT 写入 INT 列")
	}
	if got := countVia(t, db, `SELECT count(*) FROM strict_t`); got != 1 {
		t.Errorf("数据行数 = %d，期望 1", got)
	}

	// 改列名：STRICT 跟着保留
	rd := mirrorRedesign(t, svc, conn, "strict_t")
	rd.Columns[2].NewName = "title"
	rebuild(rd)
	if ddl := strings.ToUpper(ddlOf(t, db, "strict_t")); !strings.HasSuffix(ddl, "STRICT") || !strings.Contains(ddl, `"TITLE"`) {
		t.Errorf("改列名后应保留 STRICT 与新列名: %s", ddl)
	}

	// WITHOUT ROWID + STRICT：两个表选项都要保留，数据不丢
	rebuild(mirrorRedesign(t, svc, conn, "strict_wr"))
	ddl := strings.ToUpper(ddlOf(t, db, "strict_wr"))
	if !strings.Contains(ddl, "WITHOUT ROWID") || !strings.Contains(ddl, "STRICT") {
		t.Errorf("重建后应同时保留 WITHOUT ROWID 与 STRICT: %s", ddl)
	}
	if got := countVia(t, db, `SELECT count(*) FROM strict_wr`); got != 1 {
		t.Errorf("strict_wr 数据行数 = %d，期望 1", got)
	}
}

// STRICT 表的列类型受 SQLite 限制：设计器里改成 VARCHAR 等类型必须在预览期阻断，
// 不能靠"重建成普通表"蒙混过去。
func TestRedesignStrictRejectsLooseType(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE TABLE strict_t (id INTEGER PRIMARY KEY, name TEXT) STRICT`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	rd := mirrorRedesign(t, svc, conn, "strict_t")
	rd.Columns[1].Type = "VARCHAR(20)"
	p, err := svc.PreviewTableRedesign(conn, rd)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if !strings.Contains(p.Blocked, "STRICT") {
		t.Fatalf("STRICT 表使用非法列类型应阻断: %q", p.Blocked)
	}
}

// 虚拟表的结构由虚拟表模块定义：FTS5 因隐藏列被"生成列"误拦，而无隐藏列的
// R-Tree 会被当成普通表重建成空壳；影子表由虚拟表模块维护，同样不能单独改结构。
func TestRedesignBlockedOnVirtualTable(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`
		CREATE VIRTUAL TABLE ft USING fts5(body);
		CREATE VIRTUAL TABLE rt USING rtree(id, minX, maxX);`); err != nil {
		t.Fatalf("建虚拟表失败: %v", err)
	}
	for tbl, want := range map[string]string{
		"ft": "虚拟表", "rt": "虚拟表",
		"ft_data": "影子表", "rt_node": "影子表",
	} {
		p, err := svc.PreviewTableRedesign(conn, domain.TableRedesign{Table: tbl})
		if err != nil {
			t.Fatalf("预览 %s 失败: %v", tbl, err)
		}
		if !strings.Contains(p.Blocked, want) {
			t.Errorf("%s 应以%q原因阻断，实际: %q", tbl, want, p.Blocked)
		}
	}
}

// schemaObjects 返回库内全部用户对象的 type:name 清单（排序后），用于比对重建前后的对象集合。
func schemaObjects(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`SELECT type || ':' || name FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		t.Fatalf("查询对象清单失败: %v", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("读取对象清单失败: %v", err)
		}
		names = append(names, s)
	}
	return strings.Join(names, ",")
}

// 回归：表被视图引用时无法重设计——DROP TABLE 后视图悬空，RENAME 阶段 SQLite 重解析
// 全库视图/触发器直接报错，预览却没有任何提示。依赖视图（含间接依赖）、挂在依赖视图上的
// 触发器（DROP VIEW 会连带删除）与引用依赖视图的触发器都必须先删、RENAME 后恢复。
func TestRedesignRecreatesDependentViews(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`
		CREATE VIEW v_users AS SELECT id, name FROM users;
		CREATE VIEW v_summary AS SELECT count(*) AS n FROM v_users;
		CREATE TABLE audit (msg TEXT);
		CREATE TRIGGER trg_audit AFTER INSERT ON logs BEGIN INSERT INTO audit(msg) SELECT 'n=' || n FROM v_summary; END;
		CREATE TRIGGER trg_ro INSTEAD OF INSERT ON v_users BEGIN SELECT raise(abort, 'read only'); END;`); err != nil {
		t.Fatalf("初始化失败: %v", err)
	}
	before := schemaObjects(t, db)
	preview := func(rd domain.TableRedesign) domain.RedesignPreview {
		t.Helper()
		p, err := svc.PreviewTableRedesign(conn, rd)
		if err != nil {
			t.Fatalf("预览失败: %v", err)
		}
		return p
	}
	checkAlive := func() {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT n FROM v_summary`).Scan(&n); err != nil || n != 2 {
			t.Errorf("间接依赖视图应可用: err=%v n=%d", err, n)
		}
		if _, err := db.Exec(`INSERT INTO v_users VALUES (9, 'x')`); err == nil {
			t.Errorf("挂在视图上的 INSTEAD OF 触发器未恢复：写入视图应被拒绝")
		}
		if _, err := db.Exec(`INSERT INTO logs VALUES ('hello')`); err != nil {
			t.Errorf("写入 logs 失败: %v", err)
		}
		var msg string
		if err := db.QueryRow(`SELECT msg FROM audit`).Scan(&msg); err != nil || msg != "n=2" {
			t.Errorf("引用视图的触发器未恢复: err=%v msg=%q", err, msg)
		}
	}

	// ① 结构不变：预览给出提示，依赖对象全部原样恢复
	p := preview(mirrorRedesign(t, svc, conn, "users"))
	if !strings.Contains(strings.Join(p.Warnings, "\n"), "v_users") {
		t.Errorf("预览应提示将重建依赖视图，实际: %v", p.Warnings)
	}
	if err := svc.ApplyTableRedesign(conn, mirrorRedesign(t, svc, conn, "users")); err != nil {
		t.Fatalf("被视图引用的表应可重建: %v", err)
	}
	if after := schemaObjects(t, db); after != before {
		t.Errorf("重建后对象清单变化:\n前: %s\n后: %s", before, after)
	}
	checkAlive()

	// ② 视图未引用的列改名：视图按原文恢复
	rd := mirrorRedesign(t, svc, conn, "users")
	rd.Columns[2].NewName = "score2"
	if p := preview(rd); p.Blocked != "" {
		t.Fatalf("改视图未引用的列不应阻断: %s", p.Blocked)
	}
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("改视图未引用的列应可重建: %v", err)
	}
	checkAlive()

	// ③ 视图引用的列被改名/删除：按原文无法恢复 → 预览期阻断并点名视图
	mutations := map[string]func(rd *domain.TableRedesign){
		"改名": func(rd *domain.TableRedesign) { rd.Columns[1].NewName = "title" },
		"删除": func(rd *domain.TableRedesign) { rd.Columns[1].Drop = true },
	}
	for label, mutate := range mutations {
		rd := mirrorRedesign(t, svc, conn, "users")
		mutate(&rd)
		if p := preview(rd); !strings.Contains(p.Blocked, "v_users") {
			t.Errorf("视图引用的列被%s应阻断并点名视图，实际: %q", label, p.Blocked)
		}
	}

	// ④ 表重命名且被视图引用：视图 SQL 指向旧表名，仍然阻断。用一张没有外键引用、
	// 没有触发器的表，隔离出视图这一条规则
	if _, err := db.Exec(`CREATE TABLE plain (id INTEGER PRIMARY KEY, note TEXT);
		CREATE VIEW v_plain AS SELECT note FROM plain;`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	rd = mirrorRedesign(t, svc, conn, "plain")
	rd.NewTable = "plain2"
	if p := preview(rd); !strings.Contains(p.Blocked, "v_plain") {
		t.Errorf("被视图引用的表重命名应阻断并点名视图: %q", p.Blocked)
	}
}

// dependentViews 取传递闭包并按依赖序排列（被依赖者在前）；文本扫描产生的互相引用
// 不能死循环或丢视图。
func TestDependentViewsOrder(t *testing.T) {
	views := []domain.ViewInfo{
		{Name: "v_top", SQL: `CREATE VIEW v_top AS SELECT n FROM v_mid`},
		{Name: "unrelated", SQL: `CREATE VIEW unrelated AS SELECT id FROM t2`},
		{Name: "v_mid", SQL: `CREATE VIEW v_mid AS SELECT count(*) AS n FROM v_base`},
		{Name: "v_base", SQL: `CREATE VIEW v_base AS SELECT id FROM t`},
		{Name: "v_direct", SQL: `CREATE VIEW v_direct AS SELECT username FROM t`},
	}
	got := dependentViews(views, "t")
	pos := map[string]int{}
	for i, v := range got {
		if _, dup := pos[v.Name]; dup {
			t.Errorf("视图 %s 重复出现", v.Name)
		}
		pos[v.Name] = i
	}
	if _, ok := pos["unrelated"]; ok {
		t.Errorf("不引用 t 的视图不应入选: %v", pos)
	}
	if len(pos) != 4 {
		t.Fatalf("依赖视图清单不符: %v", pos)
	}
	// 被依赖者必须排在依赖者之前
	for _, pair := range [][2]string{{"v_base", "v_mid"}, {"v_mid", "v_top"}} {
		if pos[pair[0]] >= pos[pair[1]] {
			t.Errorf("%s 应排在 %s 之前: %v", pair[0], pair[1], pos)
		}
	}

	// 互相引用（只会来自文本误判）：不死循环、不丢视图
	loop := []domain.ViewInfo{
		{Name: "a", SQL: `CREATE VIEW a AS SELECT b FROM t`},
		{Name: "b", SQL: `CREATE VIEW b AS SELECT x FROM a`},
	}
	if got := dependentViews(loop, "t"); len(got) != 2 {
		t.Errorf("互相引用的视图应各出现一次，实际 %d 个", len(got))
	}
}

// 回归：提交前的外键校验曾是全库范围的——库里别处早已存在的外键违例（例如关闭外键开关
// 期间写入的历史数据）会让任何一张表的重建都失败。校验范围应收窄到"重建表 + 引用了
// 重建表的表"：PRAGMA foreign_key_check(表) 只查该表上定义的外键，不查"别人引用我"
// 的一侧，所以引用方必须单独检查，否则被引用的列改名后会留下外键失配的库。
func TestRedesignScopesForeignKeyCheck(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`
		PRAGMA foreign_keys = OFF;
		CREATE TABLE legacy_parent (id INTEGER PRIMARY KEY);
		CREATE TABLE legacy_child (pid INTEGER REFERENCES legacy_parent(id));
		INSERT INTO legacy_child VALUES (999);
		PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("构造历史违例失败: %v", err)
	}
	usersBefore := describeColumns(t, svc, conn, "users")

	// ① 与违例无关的表：可以重建
	err := svc.ApplyTableRedesign(conn, domain.TableRedesign{
		Table: "logs",
		Columns: []domain.RedesignColumn{
			{Name: "msg", Type: "TEXT"},
			{Name: "", NewName: "note", Type: "TEXT"},
		},
	})
	if err != nil {
		t.Fatalf("无关表上的外键违例不应阻断重建: %v", err)
	}

	// ② 重建的是被引用的表，且被引用的主键列改名 → 引用方失配：
	// 预览期就给出中文原因，执行被拦住（结构不变，无需回滚）
	rd := domain.TableRedesign{
		Table: "users",
		Columns: []domain.RedesignColumn{
			{Name: "id", NewName: "user_id", Type: "INTEGER", PrimaryKey: true},
			{Name: "name", Type: "TEXT", NotNull: true},
			{Name: "score", Type: "REAL"},
		},
	}
	preview, err := svc.PreviewTableRedesign(conn, rd)
	if err != nil || !strings.Contains(preview.Blocked, "外键引用") {
		t.Errorf("被引用的主键列改名应在预览期阻断并说明原因: blocked=%q err=%v", preview.Blocked, err)
	}
	if err = svc.ApplyTableRedesign(conn, rd); err == nil {
		t.Fatal("被引用的主键列改名应被拦住")
	}
	if usersBefore != describeColumns(t, svc, conn, "users") {
		t.Errorf("被拦住后 users 结构应保持原样:\n前: %s\n后: %s", usersBefore, describeColumns(t, svc, conn, "users"))
	}

	// ③ 引用了重建表的表上有违例（悬空的 orders 行）：属于本次校验范围，必须拦住并回滚。
	// 预览期拦不住数据层面的违例，靠的是提交前的 foreign_key_check(orders)
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF; INSERT INTO orders (user_id, amount) VALUES (424242, 1); PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("制造悬空的外键行失败: %v", err)
	}
	err = svc.ApplyTableRedesign(conn, domain.TableRedesign{
		Table: "users",
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "name", Type: "TEXT", NotNull: true},
			{Name: "score", Type: "REAL"},
			{Name: "", NewName: "nick", Type: "TEXT"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "外键检查未通过") {
		t.Errorf("引用了重建表的表上的违例应阻断提交: err=%v", err)
	}
	if usersBefore != describeColumns(t, svc, conn, "users") {
		t.Errorf("回滚后 users 结构应保持原样:\n前: %s\n后: %s", usersBefore, describeColumns(t, svc, conn, "users"))
	}
	if _, err := db.Exec(`INSERT INTO orders (user_id, amount) VALUES (1, 1)`); err != nil {
		t.Errorf("重建失败后外键开关应恢复: %v", err)
	}
}

// 回归：无主键表的隐式 rowid 曾在重建后被重新编号（变成 1..n）。rowid 是这类表的
// 行定位键（不变量 4），外部按 rowid 记下的引用（导出文件、日志、别的系统）会全部错位。
func TestRedesignKeepsImplicitRowid(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`INSERT INTO logs(rowid, msg) VALUES (5, 'a'), (100, 'b'), (2000, 'c')`); err != nil {
		t.Fatalf("准备数据失败: %v", err)
	}

	rd := domain.TableRedesign{
		Table: "logs",
		Columns: []domain.RedesignColumn{
			{Name: "msg", Type: "TEXT"},
			{Name: "", NewName: "note", Type: "TEXT"},
		},
	}
	preview, err := svc.PreviewTableRedesign(conn, rd)
	if err != nil || preview.Blocked != "" {
		t.Fatalf("预览不应阻断: blocked=%q err=%v", preview.Blocked, err)
	}
	if len(preview.SQL) < 2 || !strings.Contains(preview.SQL[1], "(rowid, ") {
		t.Errorf("拷数据语句应显式带上 rowid: %v", preview.SQL)
	}
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	// rowid -> msg；夹具里的触发器已插入两条 'new'（rowid 1、2），一并要求保持不变
	got := map[int64]string{}
	rows, err := db.Query(`SELECT rowid, msg FROM logs`)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	for rows.Next() {
		var id int64
		var msg string
		if err := rows.Scan(&id, &msg); err != nil {
			t.Fatalf("读取失败: %v", err)
		}
		got[id] = msg
	}
	rows.Close()
	if len(got) != 5 || got[1] != "new" || got[2] != "new" || got[5] != "a" || got[100] != "b" || got[2000] != "c" {
		t.Errorf("重建后隐式 rowid 应保持不变: %v", got)
	}

	// 去掉 INTEGER PRIMARY KEY（rowid 别名）后，隐式 rowid 沿用原来的主键值而不是重新编号
	if _, err := db.Exec(`CREATE TABLE plain (id INTEGER PRIMARY KEY, v TEXT);
		INSERT INTO plain VALUES (7, 'x'), (900, 'y');`); err != nil {
		t.Fatalf("准备 plain 表失败: %v", err)
	}
	if err := svc.ApplyTableRedesign(conn, domain.TableRedesign{
		Table: "plain",
		Columns: []domain.RedesignColumn{
			{Name: "id", Type: "INTEGER"},
			{Name: "v", Type: "TEXT"},
		},
	}); err != nil {
		t.Fatalf("去掉主键的重建失败: %v", err)
	}
	rows, err = db.Query(`SELECT rowid, id FROM plain ORDER BY rowid`)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	var pairs []string
	for rows.Next() {
		var rid, id int64
		if err := rows.Scan(&rid, &id); err != nil {
			t.Fatalf("读取失败: %v", err)
		}
		if rid != id {
			pairs = append(pairs, fmt.Sprintf("rowid=%d id=%d", rid, id))
		}
	}
	rows.Close()
	if len(pairs) > 0 {
		t.Errorf("去掉 rowid 别名后 rowid 应沿用原主键值: %v", pairs)
	}
}
