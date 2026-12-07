package services

import (
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
)

// 回归（P3-31）：删字段的阻断提示与实际不符。
//   - UNIQUE 列被约束自动创建的索引（sqlite_autoindex_*）覆盖，提示"请先删除该索引"，
//     但自动索引不能单独删除（SQLite 的 DROP INDEX 拒绝，DropIndex 也拒绝）；
//   - 其他表的外键没写明被引用列（隐式引用父表主键）时，父表的任何列都被当成"被外键引用"。
func TestDropColumnHints(t *testing.T) {
	svc, conn := newTestSchemaService(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`CREATE TABLE acct (id INTEGER PRIMARY KEY, email TEXT UNIQUE, a INT, b INT, plain INT, memo TEXT, UNIQUE (a, b));
		CREATE INDEX idx_acct_memo ON acct(memo);
		CREATE TABLE kid (id INTEGER PRIMARY KEY, uid INTEGER REFERENCES acct);
		CREATE TABLE parent3 (id INTEGER PRIMARY KEY, x INT, y INT);
		CREATE TABLE kid3 (c INT REFERENCES parent3(X))`); err != nil {
		t.Fatalf("准备失败: %v", err)
	}
	preview := func(table, column string) domain.TableOpPreview {
		t.Helper()
		p, err := svc.PreviewTableOp(conn, domain.TableOp{Kind: string(domain.OpDropColumn), Table: table, Column: column})
		if err != nil {
			t.Fatalf("预览删除 %s.%s 失败: %v", table, column, err)
		}
		return p
	}

	// 带 UNIQUE 约束的列：SQLite 本来就不允许直接删除，出路是「重新设计表」而不是删索引
	for _, col := range []string{"email", "a"} {
		if p := preview("acct", col); p.Blocked == "" || !strings.Contains(p.Blocked, "UNIQUE") ||
			!strings.Contains(p.Blocked, "重新设计") || strings.Contains(p.Blocked, "请先删除该索引") {
			t.Errorf("UNIQUE 列 %s 的阻断原因应指向表约束与重新设计表: %q", col, p.Blocked)
		}
	}
	// 普通索引覆盖的列：提示先删索引是对的
	if p := preview("acct", "memo"); p.Blocked == "" || !strings.Contains(p.Blocked, "请先删除该索引") {
		t.Errorf("普通索引覆盖的列应提示先删索引: %q", p.Blocked)
	}
	// 隐式引用父表主键的外键（kid.uid REFERENCES acct）：父表的主键列仍受保护
	if p := preview("acct", "id"); p.Blocked == "" {
		t.Error("主键列应阻断")
	}

	// 显式引用的列仍然阻断，且不区分大小写；无关的列不受影响
	if p := preview("parent3", "x"); p.Blocked == "" || !strings.Contains(p.Blocked, "外键") {
		t.Errorf("被外键显式引用的列应阻断: %q", p.Blocked)
	}
	if p := preview("parent3", "y"); p.Blocked != "" {
		t.Errorf("与外键无关的列不应阻断: %q", p.Blocked)
	}
	// 本表的外键列不能删
	if p := preview("kid", "uid"); p.Blocked == "" || !strings.Contains(p.Blocked, "外键") {
		t.Errorf("外键列应阻断: %q", p.Blocked)
	}

	// 被隐式外键引用的父表：无关的列应能真正删除
	if p := preview("acct", "plain"); p.Blocked != "" {
		t.Fatalf("隐式引用主键的外键不应阻断删除无关列: %q", p.Blocked)
	}
	if _, err := svc.ApplyTableOp(conn, domain.TableOp{Kind: string(domain.OpDropColumn), Table: "acct", Column: "plain"}); err != nil {
		t.Fatalf("删除无关列失败: %v", err)
	}
}
