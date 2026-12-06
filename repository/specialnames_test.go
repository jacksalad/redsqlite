package repository

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
)

// specialTable 表名与列名覆盖标识符白名单以外的各类字符：双引号、单引号、分号、
// 注释序列、半角/全角括号、方括号、+ % , 、SQL 关键字、结尾空格。
// 这些名字在 SQL 页或外部工具里都建得出来，界面必须照样能浏览与编辑。
const specialTable = `ord"er;--（2024）[x]`

const specialTableDDL = `CREATE TABLE "ord""er;--（2024）[x]" (
	"id" INTEGER PRIMARY KEY,
	"count+1" TEXT,
	"金额（元）" REAL,
	"a[0]" TEXT,
	"it's" TEXT,
	"x""y" TEXT,
	"50%" TEXT,
	"a,b;c" TEXT,
	"select" TEXT,
	"trailing " TEXT,
	"a
b" TEXT
)`

// specialFixture 建出特殊命名的表并写入三行（金额列带 NULL，排序列含文本/关键字/结尾空格）。
func specialFixture(t *testing.T) (*Store, string, *DataRepository, *SchemaRepository, *sql.DB) {
	t.Helper()
	store, conn := newTestStore(t)
	db, _ := store.DB(conn)
	if _, err := db.Exec(specialTableDDL); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO "ord""er;--（2024）[x]" VALUES
		(1, 'b', 1.5, 'x1', 'i1', 'q1', 'p1', 'abc', 'k1', 't1', 'n1'),
		(2, 'a', NULL, 'x2', 'i2', 'q2', 'p2', 'abd', 'k2', 't2', 'n2'),
		(3, 'c', 2.5, 'x3', 'i3', 'q3', 'p3', 'abe', 'k3', 't3', 'n3')`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	return store, conn, NewDataRepository(store, conn), NewSchemaRepository(store, conn), db
}

func idsOf(t *testing.T, data *domain.TableData) []int64 {
	t.Helper()
	idx := indexOf(data.Columns, "id")
	if idx < 0 {
		t.Fatalf("结果集缺少 id 列: %v", data.Columns)
	}
	var ids []int64
	for _, row := range data.Rows {
		v, ok := row[idx].(int64)
		if !ok {
			t.Fatalf("id 列应为整数: %#v", row[idx])
		}
		ids = append(ids, v)
	}
	return ids
}

func equalInts(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// 回归（P2-14）：列名/表名含白名单以外的字符时，排序、筛选、编辑一律报
// "标识符包含非法字符"。白名单只应约束用户新建的名字，对已存在对象的引用
// 只要能安全引用即可。
func TestSpecialNamesBrowseAndEdit(t *testing.T) {
	_, _, data, schema, db := specialFixture(t)
	ctx := context.Background()

	cols, err := schema.GetTableColumns(specialTable)
	if err != nil || len(cols) != 11 || cols[1].Name != "count+1" {
		t.Fatalf("读取列清单失败: %d 列 err=%v", len(cols), err)
	}

	// 排序浏览（游标模式）：排序列 count+1，复合游标翻页
	res, err := data.GetTableData(ctx, domain.TableDataRequest{Table: specialTable, OrderBy: "count+1", PageSize: 2})
	if err != nil {
		t.Fatalf("按 count+1 排序失败: %v", err)
	}
	if !res.CursorMode || !equalInts(idsOf(t, &res), []int64{2, 1}) || res.NextCursor == "" || !res.HasNext {
		t.Fatalf("第一页应为游标模式且按 count+1 升序: cursorMode=%v ids=%v next=%q", res.CursorMode, idsOf(t, &res), res.NextCursor)
	}
	res, err = data.GetTableData(ctx, domain.TableDataRequest{Table: specialTable, OrderBy: "count+1", PageSize: 2, Cursor: res.NextCursor})
	if err != nil || !equalInts(idsOf(t, &res), []int64{3}) || res.HasNext {
		t.Fatalf("第二页应只剩 id=3: err=%v ids=%v hasNext=%v", err, idsOf(t, &res), res.HasNext)
	}
	// 关键字与结尾空格的列名同样可排序（降序）
	res, err = data.GetTableData(ctx, domain.TableDataRequest{Table: specialTable, OrderBy: "select ", OrderDesc: true, PageSize: 50})
	if err != nil || !equalInts(idsOf(t, &res), []int64{3, 2, 1}) {
		t.Fatalf("按 select 列降序失败: err=%v ids=%v", err, idsOf(t, &res))
	}
	// 排序列含 NULL → 回退 OFFSET，特殊列名同样可用
	res, err = data.GetTableData(ctx, domain.TableDataRequest{Table: specialTable, OrderBy: "金额（元）", OrderDesc: true, PageSize: 2, Page: 2})
	if err != nil || res.CursorMode || !equalInts(idsOf(t, &res), []int64{2}) {
		t.Fatalf("金额列排序应回退 OFFSET 分页: err=%v cursorMode=%v ids=%v", err, res.CursorMode, idsOf(t, &res))
	}

	// 跨列文本过滤：表里有一列名含换行，不能因此让整个过滤失败
	res, err = data.GetTableData(ctx, domain.TableDataRequest{Table: specialTable, Filter: "abc", PageSize: 50})
	if err != nil || !equalInts(idsOf(t, &res), []int64{1}) {
		t.Fatalf("文本过滤失败: err=%v ids=%v", err, idsOf(t, &res))
	}
	// 结构化筛选 + 行数统计共用同一套条件
	cond := []domain.FilterCondition{{Column: "a,b;c", Op: domain.FilterLike, Value: "ab"}}
	res, err = data.GetTableData(ctx, domain.TableDataRequest{Table: specialTable, Conditions: cond, PageSize: 50})
	if err != nil || !equalInts(idsOf(t, &res), []int64{1, 2, 3}) {
		t.Fatalf("结构化筛选失败: err=%v ids=%v", err, idsOf(t, &res))
	}
	if n, err := data.CountFiltered(ctx, specialTable, "", []domain.FilterCondition{{Column: "50%", Op: domain.FilterEq, Value: "p2"}}); err != nil || n != 1 {
		t.Fatalf("条件计数失败: n=%d err=%v", n, err)
	}

	// 编辑：改单元格、插入、复制、删除
	if n, err := data.UpdateCell(ctx, specialTable, map[string]any{"id": float64(1)}, "x\"y", "changed"); err != nil || n != 1 {
		t.Fatalf("更新含双引号的列失败: n=%d err=%v", n, err)
	}
	if id, err := data.InsertRow(ctx, specialTable, map[string]any{"a[0]": "z", "it's": "s"}); err != nil || id != 4 {
		t.Fatalf("插入失败: id=%d err=%v", id, err)
	}
	if n, err := data.DuplicateRows(ctx, specialTable, []map[string]any{{"id": float64(4)}}); err != nil || n != 1 {
		t.Fatalf("复制行失败: n=%d err=%v", n, err)
	}
	if n, err := data.DeleteRows(ctx, specialTable, []map[string]any{{"id": float64(4)}, {"id": float64(5)}}); err != nil || n != 2 {
		t.Fatalf("删除行失败: n=%d err=%v", n, err)
	}
	var got string
	if err := db.QueryRow(`SELECT "x""y" FROM "ord""er;--（2024）[x]" WHERE id = 1`).Scan(&got); err != nil || got != "changed" {
		t.Fatalf("更新未生效: %q err=%v", got, err)
	}

	// 含控制字符的列名不能进 SQL：不能排序（给出中文原因），也不能借筛选条件注入
	_, err = data.GetTableData(ctx, domain.TableDataRequest{Table: specialTable, OrderBy: "a\nb"})
	if err == nil || !strings.Contains(err.Error(), "非法") {
		t.Errorf("含换行的排序列应被拒绝: %v", err)
	}
	_, err = data.CountFiltered(ctx, specialTable, "", []domain.FilterCondition{{Column: "a\nb", Op: domain.FilterEq, Value: "1"}})
	if err == nil {
		t.Errorf("含换行的筛选列应被拒绝: %v", err)
	}
	// 表名/列名仍不能为空或只有空白
	if _, err := data.GetTableData(ctx, domain.TableDataRequest{Table: "  "}); err == nil {
		t.Errorf("空白表名应被拒绝")
	}
}

// 回归（P2-14）：BLOB 查看器对特殊列名同样不可用。
func TestSpecialNamesBlob(t *testing.T) {
	_, _, data, _, db := specialFixture(t)
	ctx := context.Background()
	if _, err := db.Exec(`ALTER TABLE "ord""er;--（2024）[x]" ADD COLUMN "附件(份)" BLOB`); err != nil {
		t.Fatalf("加列失败: %v", err)
	}
	if _, err := db.Exec(`UPDATE "ord""er;--（2024）[x]" SET "附件(份)" = x'89504e47' WHERE id = 1`); err != nil {
		t.Fatalf("写入 BLOB 失败: %v", err)
	}
	content, err := data.GetCellBlob(ctx, specialTable, map[string]any{"id": float64(1)}, "附件(份)")
	if err != nil || content.Size != 4 {
		t.Fatalf("读取 BLOB 失败: size=%d err=%v", content.Size, err)
	}
}
