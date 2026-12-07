package services

import (
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
)

// 体验优化 5：影子表（FTS / R-Tree 等虚拟表的内部表）在对象树里折叠为只读，
// 结构操作在后端统一阻断——单独删改影子表会让虚拟表损坏。
func TestTableOpBlocksShadowTables(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	if _, err := db.Exec(`CREATE VIRTUAL TABLE notes USING fts5(content); INSERT INTO notes VALUES ('hello');`); err != nil {
		t.Fatalf("创建虚拟表失败: %v", err)
	}
	svc := NewSchemaService(qsvc.store, testTasks())

	cases := []struct {
		name   string
		op     domain.TableOp
		blocks bool
		wantEr string
	}{
		{"删影子表", domain.TableOp{Kind: "dropTable", Table: "notes_data"}, true, "影子表"},
		{"影子表改名", domain.TableOp{Kind: "renameTable", Table: "notes_idx", NewName: "x"}, true, "影子表"},
		{"影子表删列", domain.TableOp{Kind: "dropColumn", Table: "notes_content", Column: "c0"}, true, "影子表"},
		{"虚拟表加列", domain.TableOp{Kind: "addColumn", Table: "notes", ColumnSpec: &domain.ColumnSpec{Name: "extra", Type: "TEXT"}}, true, "虚拟表"},
		{"虚拟表改名", domain.TableOp{Kind: "renameTable", Table: "notes", NewName: "notes2"}, false, ""},
		{"虚拟表删除", domain.TableOp{Kind: "dropTable", Table: "notes"}, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			preview, err := svc.PreviewTableOp(conn, c.op)
			if err != nil {
				t.Fatalf("PreviewTableOp: %v", err)
			}
			if (preview.Blocked != "") != c.blocks {
				t.Fatalf("阻断状态应为 %v，得到 %q", c.blocks, preview.Blocked)
			}
			if c.blocks && !strings.Contains(preview.Blocked, c.wantEr) {
				t.Errorf("阻断原因应含 %q，得到 %q", c.wantEr, preview.Blocked)
			}
		})
	}
}
