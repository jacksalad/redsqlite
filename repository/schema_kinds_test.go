package repository

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/identifier"
)

// 体验优化 5：对象树要把虚拟表与它的影子表和普通表区分开（影子表折叠、只读），
// 并支持按列名搜索。

func TestGetSchemaClassifiesVirtualAndShadowTables(t *testing.T) {
	store, conn := newTestStore(t)
	db, _ := store.DB(conn)
	if _, err := db.Exec(`
		CREATE VIRTUAL TABLE notes USING fts5(content);
		CREATE VIRTUAL TABLE rect USING rtree(id, minX, maxX, minY, maxY);`); err != nil {
		t.Fatalf("创建虚拟表失败: %v", err)
	}
	info, err := NewSchemaRepository(store, conn).GetSchema()
	if err != nil {
		t.Fatalf("GetSchema: %v", err)
	}

	kinds := map[string]string{}
	for _, tb := range info.Tables {
		kinds[tb.Name] = tb.Kind
		if strings.HasPrefix(tb.Name, "sqlite_") {
			t.Errorf("内部表 %q 不应出现在表列表里", tb.Name)
		}
	}
	want := map[string]string{
		"users": "", "logs": "",
		"notes": "virtual", "notes_data": "shadow", "notes_idx": "shadow",
		"notes_content": "shadow", "notes_docsize": "shadow", "notes_config": "shadow",
		"rect": "virtual", "rect_node": "shadow", "rect_parent": "shadow", "rect_rowid": "shadow",
	}
	for name, kind := range want {
		if kinds[name] != kind {
			t.Errorf("表 %q 的类别应为 %q，得到 %q", name, kind, kinds[name])
		}
	}
}

func TestSearchColumns(t *testing.T) {
	store, conn := newTestStore(t)
	schema := NewSchemaRepository(store, conn)

	// 表在前、视图在后，各自按名字排序；列按定义顺序
	hits, err := schema.SearchColumns("name")
	if err != nil {
		t.Fatalf("SearchColumns: %v", err)
	}
	want := []domain.ColumnMatch{{Table: "users", Column: "name"}, {Table: "v_users", Column: "name"}}
	if !reflect.DeepEqual(hits, want) {
		t.Errorf("SearchColumns(name) = %+v, want %+v", hits, want)
	}

	// 大小写不敏感；空查询不搜
	hits, err = schema.SearchColumns("ID")
	if err != nil {
		t.Fatalf("SearchColumns: %v", err)
	}
	if len(hits) != 2 || hits[0].Table != "users" || hits[0].Column != "id" || hits[1].Table != "v_users" {
		t.Errorf("SearchColumns(ID) = %+v", hits)
	}
	for _, empty := range []string{"", "   "} {
		if hits, err = schema.SearchColumns(empty); err != nil || len(hits) != 0 {
			t.Errorf("空查询不应搜索: %+v, %v", hits, err)
		}
	}

	if hits, err = schema.SearchColumns("no-such-column"); err != nil || len(hits) != 0 {
		t.Errorf("没有匹配应为空: %+v, %v", hits, err)
	}
}

// 影子表只读：浏览时不标记为可编辑，直接写入一律拒绝——写坏影子表会让虚拟表损坏。
func TestShadowTablesAreReadOnly(t *testing.T) {
	store, conn := newTestStore(t)
	db, _ := store.DB(conn)
	if _, err := db.Exec(`CREATE VIRTUAL TABLE notes USING fts5(content); INSERT INTO notes VALUES ('hello');`); err != nil {
		t.Fatalf("创建虚拟表失败: %v", err)
	}
	data := NewDataRepository(store, conn)
	ctx := context.Background()

	page, err := data.GetTableData(ctx, domain.TableDataRequest{Table: "notes_data", Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("GetTableData: %v", err)
	}
	if page.Editable {
		t.Errorf("影子表的浏览结果不应标记为可编辑")
	}

	key := map[string]any{identifier.RowidName: 1}
	writes := map[string]func() error{
		"InsertRow": func() error {
			_, err := data.InsertRow(ctx, "notes_data", map[string]any{"k": 1})
			return err
		},
		"UpdateCell": func() error {
			_, err := data.UpdateCell(ctx, "notes_data", key, "v", "x")
			return err
		},
		"DeleteRows": func() error {
			_, err := data.DeleteRows(ctx, "notes_data", []map[string]any{key})
			return err
		},
		"DuplicateRows": func() error {
			_, err := data.DuplicateRows(ctx, "notes_data", []map[string]any{key})
			return err
		},
	}
	for name, write := range writes {
		if err := write(); err == nil || !strings.Contains(err.Error(), "影子表") {
			t.Errorf("影子表上的 %s 应被拒绝并说明原因，得到 %v", name, err)
		}
	}

	// 虚拟表与普通表不受影响
	for _, table := range []string{"notes", "users"} {
		if _, editable, err := data.KeyColumns(table); err != nil || !editable {
			t.Errorf("%s 应保持可编辑: %v", table, err)
		}
	}
}
