package services

import (
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
)

// TestViewDesignerCreateApply 新建视图：预览 SQL 由后端生成、重名阻断、
// 执行后可查询，非法主体（写入语句/多语句/PRAGMA）被拒绝。
func TestViewDesignerCreateApply(t *testing.T) {
	svc, conn := newTestSchemaService(t)

	// 正常创建
	p, err := svc.PreviewCreateView(conn, domain.ViewSpec{Name: "v_adult", Body: "SELECT id, name FROM users WHERE score > 85"})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked != "" {
		t.Fatalf("不应阻断: %s", p.Blocked)
	}
	if len(p.SQL) != 1 || !strings.Contains(p.SQL[0], `CREATE VIEW "v_adult" AS SELECT id, name FROM users WHERE score > 85`) {
		t.Fatalf("SQL 不符: %v", p.SQL)
	}
	if _, err := svc.ApplyCreateView(conn, domain.ViewSpec{Name: "v_adult", Body: "SELECT id, name FROM users WHERE score > 85"}); err != nil {
		t.Fatalf("执行失败: %v", err)
	}

	// 重名阻断
	p, err = svc.PreviewCreateView(conn, domain.ViewSpec{Name: "v_adult", Body: "SELECT 1"})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked == "" || !strings.Contains(p.Blocked, "同名") {
		t.Fatalf("重名应阻断: %q", p.Blocked)
	}

	// 非查询主体 / 多语句注入 / PRAGMA
	for _, body := range []string{
		"DELETE FROM users",
		"SELECT 1; DROP TABLE users",
		"PRAGMA user_version",
		"",
	} {
		p, err := svc.PreviewCreateView(conn, domain.ViewSpec{Name: "v_bad", Body: body})
		if err != nil {
			t.Fatalf("预览失败: %v", err)
		}
		if p.Blocked == "" {
			t.Fatalf("主体 %q 应被阻断", body)
		}
	}

	// 非法视图名
	if _, err := svc.ApplyCreateView(conn, domain.ViewSpec{Name: `bad"name`, Body: "SELECT 1"}); err == nil {
		t.Fatal("非法视图名应报错")
	}
}

// TestViewDesignerAlter 修改视图 = DROP+CREATE 单事务；
// 引用该视图的其他视图得到警告提示。
func TestViewDesignerAlter(t *testing.T) {
	svc, conn := newTestSchemaService(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE VIEW v_high AS SELECT * FROM v_users WHERE id > 1`); err != nil {
		t.Fatalf("建嵌套视图失败: %v", err)
	}

	p, err := svc.PreviewAlterView(conn, domain.ViewSpec{Name: "v_users", Body: "SELECT id FROM users"})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked != "" {
		t.Fatalf("不应阻断: %s", p.Blocked)
	}
	if len(p.SQL) != 2 || !strings.HasPrefix(p.SQL[0], `DROP VIEW "v_users"`) || !strings.HasPrefix(p.SQL[1], `CREATE VIEW "v_users"`) {
		t.Fatalf("DROP+CREATE 不符: %v", p.SQL)
	}
	joined := strings.Join(p.Warnings, "\n")
	if !strings.Contains(joined, "v_high") {
		t.Fatalf("应提示引用视图: %v", p.Warnings)
	}

	if err := svc.ApplyAlterView(conn, domain.ViewSpec{Name: "v_users", Body: "SELECT id FROM users"}); err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	// 嵌套视图引用的 name 列已不存在（SQLite 运行时才报错，符合预期）
	// 注意：单连接池（SetMaxOpenConns(1)）下 Query 的 rows 必须及时关闭，否则阻塞后续查询
	rows, err := db.Query(`SELECT * FROM v_users`)
	if err != nil {
		t.Fatalf("新视图应可查询: %v", err)
	}
	rows.Close()

	// 修改不存在的视图 → 阻断
	p, err = svc.PreviewAlterView(conn, domain.ViewSpec{Name: "v_missing", Body: "SELECT 1"})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked == "" {
		t.Fatal("不存在的视图应阻断")
	}

	// 修改表对象 → 阻断
	p, err = svc.PreviewAlterView(conn, domain.ViewSpec{Name: "users", Body: "SELECT 1"})
	if err != nil || p.Blocked == "" {
		t.Fatalf("修改表对象应阻断: %v %q", err, p.Blocked)
	}

	// 重命名视图：DROP 旧名 + CREATE 新名；引用旧名的对象得到警告
	p, err = svc.PreviewAlterView(conn, domain.ViewSpec{OldName: "v_high", Name: "v_top", Body: "SELECT 1 AS n"})
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked != "" {
		t.Fatalf("重命名不应阻断: %s", p.Blocked)
	}
	if len(p.SQL) != 2 || !strings.Contains(p.SQL[0], `DROP VIEW "v_high"`) || !strings.Contains(p.SQL[1], `CREATE VIEW "v_top"`) {
		t.Fatalf("重命名 SQL 不符: %v", p.SQL)
	}
	// 重命名到已存在名称 → 阻断
	p, err = svc.PreviewAlterView(conn, domain.ViewSpec{OldName: "v_high", Name: "users", Body: "SELECT 1"})
	if err != nil || p.Blocked == "" {
		t.Fatalf("重命名到同名对象应阻断: %v %q", err, p.Blocked)
	}
	if err := svc.ApplyAlterView(conn, domain.ViewSpec{OldName: "v_high", Name: "v_top", Body: "SELECT 1 AS n"}); err != nil {
		t.Fatalf("重命名执行失败: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('v_high','v_top')`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("重命名结果错误: %d %v", n, err)
	}
}

// TestViewDesignerDrop 删除视图：引用警告、非视图对象阻断。
func TestViewDesignerDrop(t *testing.T) {
	svc, conn := newTestSchemaService(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE VIEW v_high AS SELECT * FROM v_users WHERE id > 1`); err != nil {
		t.Fatalf("建嵌套视图失败: %v", err)
	}

	p, err := svc.PreviewDropView(conn, "v_users")
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Blocked != "" {
		t.Fatalf("不应阻断: %s", p.Blocked)
	}
	joined := strings.Join(p.Warnings, "\n")
	if !strings.Contains(joined, "v_high") {
		t.Fatalf("应警告引用视图: %v", p.Warnings)
	}

	if err := svc.DropView(conn, "v_users"); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'v_users'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("视图应已删除: %d %v", n, err)
	}

	p2, err := svc.PreviewDropView(conn, "users")
	if err != nil || p2.Blocked == "" {
		t.Fatalf("删除表对象应阻断: %v %q", err, p2.Blocked)
	}
}

// TestGetViewDefinition 编辑回填：从 sqlite_master 原文提取 SELECT 主体。
func TestGetViewDefinition(t *testing.T) {
	svc, conn := newTestSchemaService(t)
	db, _ := svc.store.DB(conn)

	spec, err := svc.GetViewDefinition(conn, "v_users")
	if err != nil {
		t.Fatalf("读取定义失败: %v", err)
	}
	if spec.Name != "v_users" || !strings.Contains(spec.Body, "SELECT id, name FROM users") {
		t.Fatalf("定义解析错误: %+v", spec)
	}

	// 特殊名称（含空格与中文）
	if _, err := db.Exec(`CREATE VIEW "我的 视图" AS SELECT 1 AS n`); err != nil {
		t.Fatalf("建视图失败: %v", err)
	}
	spec, err = svc.GetViewDefinition(conn, "我的 视图")
	if err != nil {
		t.Fatalf("读取定义失败: %v", err)
	}
	if spec.Name != "我的 视图" || !strings.Contains(spec.Body, "SELECT 1 AS n") {
		t.Fatalf("特殊名称解析错误: %+v", spec)
	}

	// 非视图对象
	if _, err := svc.GetViewDefinition(conn, "users"); err == nil {
		t.Fatal("读取表对象应报错")
	}
}

// 回归（P3-29）：SQL 页可以建出不加引号的非 ASCII 视图名（SQLite 裸标识符允许任意
// 非 ASCII 字符）。解析 CREATE VIEW 原文时裸名只认 ASCII，匹配不上就把整条 DDL 当成
// 主体回填——设计器里显示的是 `CREATE VIEW … AS SELECT …`，一保存就报
// "视图主体必须是 SELECT"。SQLite 保存建视图语句时会去掉 IF NOT EXISTS、schema 前缀
// 与注释，所以原文总是 CREATE VIEW <名> AS <主体> 的形态。
func TestGetViewDefinitionBareNames(t *testing.T) {
	svc, conn := newTestSchemaService(t)
	db, _ := svc.store.DB(conn)
	for _, name := range []string{"订单汇总", "v$1", "_v", "V1", "混合Abc9"} {
		if _, err := db.Exec("CREATE VIEW " + name + " AS SELECT id FROM users"); err != nil {
			t.Fatalf("建视图失败: %v", err)
		}
		spec, err := svc.GetViewDefinition(conn, name)
		if err != nil || spec.Name != name || spec.Body != "SELECT id FROM users" {
			t.Fatalf("视图 %q 的定义解析错误: %+v err=%v", name, spec, err)
		}
		// 回填的主体必须能原样保存
		p, err := svc.PreviewAlterView(conn, domain.ViewSpec{Name: name, OldName: name, Body: spec.Body})
		if err != nil || p.Blocked != "" {
			t.Fatalf("视图 %q 回填的主体应能保存: blocked=%q err=%v", name, p.Blocked, err)
		}
	}
}

// parseViewDDL 的四种引用形式与解析失败的兜底：解析不了时明确报错，
// 而不是把整条 DDL 当成主体。
func TestParseViewDDL(t *testing.T) {
	cases := []struct{ ddl, name, body string }{
		{"CREATE VIEW v AS SELECT 1", "v", "SELECT 1"},
		{"CREATE VIEW 订单 AS SELECT id FROM t", "订单", "SELECT id FROM t"},
		{`CREATE VIEW "我的 视图" AS SELECT 1 AS n`, "我的 视图", "SELECT 1 AS n"},
		{`CREATE VIEW "v""q" AS SELECT 2`, `v"q`, "SELECT 2"},
		{"CREATE VIEW [v br] AS SELECT 3", "v br", "SELECT 3"},
		{"CREATE VIEW `v bt` AS SELECT 4", "v bt", "SELECT 4"},
		{"  CREATE view\n  v\n  as\n  SELECT 5  ", "v", "SELECT 5"},
	}
	for _, c := range cases {
		name, body, err := parseViewDDL(c.ddl)
		if err != nil || name != c.name || body != c.body {
			t.Errorf("parseViewDDL(%q) = %q, %q, %v; want %q, %q", c.ddl, name, body, err, c.name, c.body)
		}
	}
	for _, ddl := range []string{"", "SELECT 1", "CREATE TABLE v (x)", "CREATE VIEW \"unterminated AS SELECT 1", "CREATE VIEW 1 AS SELECT 1"} {
		if _, _, err := parseViewDDL(ddl); err == nil {
			t.Errorf("parseViewDDL(%q) 应报错", ddl)
		}
	}
}
