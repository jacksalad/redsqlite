package services

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readExportedCSV 读取导出的 CSV（去掉 BOM 后解析）。
func readExportedCSV(t *testing.T, path string) [][]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取导出文件失败: %v", err)
	}
	if len(data) >= 3 && data[0] == 0xEF {
		data = data[3:]
	}
	rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil {
		t.Fatalf("解析导出的 CSV 失败: %v", err)
	}
	return rows
}

// 回归（P3-23 / P3-24）：CSV 的公式前缀转义默认开启，可经设置关闭；
// XLSX 有单元格超出上限被截断时，结果里带上数量供前端提示。
func TestExportFollowsSettings(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	if _, err := db.Exec(`CREATE TABLE inj (id INTEGER PRIMARY KEY, v TEXT);
		INSERT INTO inj VALUES (1, '=1+1'), (2, '+8613800000000')`); err != nil {
		t.Fatalf("准备数据失败: %v", err)
	}
	svc := NewExportService(qsvc.store, qsvc.apps, testTasks())

	export := func(t *testing.T) [][]string {
		t.Helper()
		out := filepath.Join(t.TempDir(), "inj.csv")
		if _, err := svc.ExportTable(conn, "inj", "csv", out); err != nil {
			t.Fatalf("导出失败: %v", err)
		}
		return readExportedCSV(t, out)
	}
	rows := export(t)
	if len(rows) != 3 || rows[1][1] != "'=1+1" || rows[2][1] != "+8613800000000" {
		t.Errorf("默认应转义公式前缀、放过纯数字: %q", rows)
	}

	next := qsvc.apps.Settings()
	next.ExportRawCSV = true
	if _, err := qsvc.apps.UpdateSettings(next); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	rows = export(t)
	if len(rows) != 3 || rows[1][1] != "=1+1" {
		t.Errorf("关闭转义后应原样写出: %q", rows)
	}

	if _, err := db.Exec(`CREATE TABLE big (note TEXT); INSERT INTO big VALUES (?)`, strings.Repeat("x", 40000)); err != nil {
		t.Fatalf("准备数据失败: %v", err)
	}
	res, err := svc.ExportTable(conn, "big", "xlsx", filepath.Join(t.TempDir(), "big.xlsx"))
	if err != nil {
		t.Fatalf("导出 XLSX 失败: %v", err)
	}
	if res.Truncated != 1 {
		t.Errorf("应报告 1 个被截断的单元格，实际 %d", res.Truncated)
	}
}
