package services

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/internal/tabular"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// 体验优化 3："导入到新表"（建表与导入同事务）、CSV 编码与分隔符的选择。

func writeImportFile(t *testing.T, name string, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写导入文件失败: %v", err)
	}
	return path
}

func colDef(name, typ string) tabular.ColumnDef {
	return tabular.ColumnDef{Name: name, Type: typ}
}

func TestPreviewImportReportsOptionsAndInferredColumns(t *testing.T) {
	qsvc, _, _ := newQueryFixture(t)
	svc := NewImportService(qsvc.store, testTasks())

	// 中文 Windows 的 Excel 导出的 CSV 默认是 GBK：预览要报告识别结果并给出列定义建议
	gbk, _, err := transform.String(simplifiedchinese.GBK.NewEncoder(), "订单 ID;金额(元);备注\n1;9.5;甲\n2;10;\n")
	if err != nil {
		t.Fatalf("GBK 编码失败: %v", err)
	}
	path := writeImportFile(t, "orders.csv", gbk)
	p, err := svc.PreviewImport(path, "", true, "", "")
	if err != nil {
		t.Fatalf("PreviewImport: %v", err)
	}
	if p.Encoding != "gbk" || p.Delim != ";" {
		t.Errorf("应识别出 GBK 与分号，得到 %q %q", p.Encoding, p.Delim)
	}
	want := []tabular.ColumnDef{
		colDef("订单 ID", tabular.TypeInteger), colDef("金额_元", tabular.TypeReal), colDef("备注", tabular.TypeText),
	}
	if len(p.Inferred) != len(want) {
		t.Fatalf("推断的列定义应与表头一一对应: %+v", p.Inferred)
	}
	for i := range want {
		if p.Inferred[i] != want[i] {
			t.Errorf("第 %d 列应推断为 %+v，得到 %+v", i+1, want[i], p.Inferred[i])
		}
	}
	if len(p.Rows) != 2 || p.Rows[0][2] != "甲" {
		t.Errorf("预览数据应按 GBK 正确解码: %+v", p.Rows)
	}

	// 用户覆盖编码/分隔符后，预览按覆盖值解析（这里故意选错的组合：整行成一列）
	p, err = svc.PreviewImport(path, "", true, "utf-8", ",")
	if err != nil {
		t.Fatalf("PreviewImport(override): %v", err)
	}
	if p.Encoding != "utf-8" || p.Delim != "," || len(p.Columns) != 1 {
		t.Errorf("覆盖后应按 UTF-8 与逗号解析（整行成一列）: %q %q %d 列", p.Encoding, p.Delim, len(p.Columns))
	}

	// 分隔符非法：明确报错
	if _, err := svc.PreviewImport(path, "", true, "", "ab"); err == nil || !strings.Contains(err.Error(), "分隔符") {
		t.Errorf("非法分隔符应报错，得到 %v", err)
	}
}

func TestImportToNewTable(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	path := writeImportFile(t, "orders.csv", "订单 ID,金额(元),备注\n1,9.5,甲\n2,10,\n3,7.25,丙\n")
	svc := NewImportService(qsvc.store, testTasks())

	// 客户端传来的 Mapping / Table 在"导入到新表"下应被服务端按列定义覆盖
	res, err := svc.Import(conn, tabular.ImportRequest{
		Path: path, HasHeader: true, EmptyAsNull: true, Table: "t", Mapping: []string{"id"},
		NewTable: &tabular.NewTableSpec{Name: "orders", Columns: []tabular.ColumnDef{
			colDef("订单 ID", "INTEGER"), colDef("金额_元", "REAL"), colDef("备注", "TEXT"),
		}},
	})
	if err != nil {
		t.Fatalf("导入到新表失败: %v", err)
	}
	if res.Inserted != 3 {
		t.Errorf("应导入 3 行，得到 %d", res.Inserted)
	}

	rows, err := db.Query(`SELECT name, type FROM pragma_table_info('orders') ORDER BY cid`)
	if err != nil {
		t.Fatalf("读取新表结构失败: %v", err)
	}
	var cols []string
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			rows.Close()
			t.Fatalf("扫描失败: %v", err)
		}
		cols = append(cols, name+" "+typ)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("关闭结果集失败: %v", err)
	}
	if got := strings.Join(cols, ", "); got != "订单 ID INTEGER, 金额_元 REAL, 备注 TEXT" {
		t.Errorf("新表结构不对: %s", got)
	}

	// 值按 TEXT 绑定后由列亲和性转换；空单元格按 NULL 写入
	var kind1, kind2 string
	var note sql.NullString
	if err := db.QueryRow(`SELECT typeof("订单 ID"), typeof("金额_元"), 备注 FROM orders WHERE rowid = 2`).
		Scan(&kind1, &kind2, &note); err != nil {
		t.Fatalf("读取新表数据失败: %v", err)
	}
	if kind1 != "integer" || kind2 != "real" || note.Valid {
		t.Errorf("列类型应生效、空值应为 NULL: %s %s %+v", kind1, kind2, note)
	}
	var nulls int
	if err := db.QueryRow(`SELECT COUNT(*) FROM orders WHERE 备注 IS NULL`).Scan(&nulls); err != nil || nulls != 1 {
		t.Errorf("应有 1 个 NULL，得到 %d（%v）", nulls, err)
	}
	// 原有的表 t 不受影响
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil || n != 0 {
		t.Errorf("表 t 不应被写入: %d（%v）", n, err)
	}
}

func TestImportToNewTableRejectsBadSpecs(t *testing.T) {
	qsvc, conn, _ := newQueryFixture(t)
	svc := NewImportService(qsvc.store, testTasks())
	path := writeImportFile(t, "a.csv", "a,b\n1,2\n")
	cols := []tabular.ColumnDef{colDef("a", "INTEGER"), colDef("b", "TEXT")}

	cases := []struct {
		name   string
		spec   *tabular.NewTableSpec
		wantEr string
	}{
		{"与已有表同名（忽略大小写）", &tabular.NewTableSpec{Name: "LOG", Columns: cols}, "已经"},
		{"表名非法", &tabular.NewTableSpec{Name: "a;b", Columns: cols}, "表名非法"},
		{"表名为空", &tabular.NewTableSpec{Name: " ", Columns: cols}, "表名"},
		{"没有列", &tabular.NewTableSpec{Name: "nt"}, "字段"},
		{"列名非法", &tabular.NewTableSpec{Name: "nt", Columns: []tabular.ColumnDef{colDef("a\"b", "TEXT")}}, "非法"},
		{"列名重复", &tabular.NewTableSpec{Name: "nt", Columns: []tabular.ColumnDef{colDef("a", "TEXT"), colDef("a", "TEXT")}}, "重复"},
		{"类型名夹带约束", &tabular.NewTableSpec{Name: "nt", Columns: []tabular.ColumnDef{colDef("a", "INT, UNIQUE")}}, "类型非法"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := svc.Import(conn, tabular.ImportRequest{Path: path, HasHeader: true, NewTable: c.spec})
			if err == nil || !strings.Contains(err.Error(), c.wantEr) {
				t.Fatalf("应报含 %q 的错误，得到 %v", c.wantEr, err)
			}
		})
	}
	// 以上的新表名一个都不能留下
	db, _ := qsvc.store.DB(conn)
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('LOG', 'nt')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("被拒绝的导入不应建表: %d（%v）", n, err)
	}
}

// 建表与导入在同一个事务里：导入中途失败时新表也不能留下。
func TestImportToNewTableRollsBack(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	// 第 2 条数据行缺一列
	path := writeImportFile(t, "ragged.csv", "a,b\n1,2\n3\n")
	svc := NewImportService(qsvc.store, testTasks())

	_, err := svc.Import(conn, tabular.ImportRequest{
		Path: path, HasHeader: true,
		NewTable: &tabular.NewTableSpec{Name: "nt", Columns: []tabular.ColumnDef{colDef("a", "INTEGER"), colDef("b", "INTEGER")}},
	})
	if err == nil || !strings.Contains(err.Error(), "第 2 行") {
		t.Fatalf("应因第 2 行缺列而失败，得到 %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'nt'`).Scan(&count); err != nil || count != 0 {
		t.Errorf("失败的导入不应留下新表: %d 张（%v）", count, err)
	}
}
