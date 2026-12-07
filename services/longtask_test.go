package services

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/redjack/redsqlite/internal/tabular"
	"github.com/redjack/redsqlite/internal/taskreg"
)

// 体验优化 2：长任务统一登记到 taskreg，可以从一处界面看进度并中止。
// 中止后不能留下半截文件或半截数据。

// testTasks 测试夹具用的任务登记表（不接事件）。
func testTasks() *taskreg.Registry {
	return taskreg.New(nil)
}

// seedBigTable 造一张足够大的表，保证导出/行数统计在中途还在跑。
func seedBigTable(t *testing.T, db *sql.DB, rows int) {
	t.Helper()
	if _, err := db.Exec(`DROP TABLE IF EXISTS big;
		CREATE TABLE big (id INTEGER PRIMARY KEY, name TEXT);
		WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ` + fmt.Sprint(rows) + `)
		INSERT INTO big (id, name) SELECT x, 'name' || x FROM c`); err != nil {
		t.Fatalf("准备大表失败: %v", err)
	}
}

// cancelWhenRunning 等登记表里出现 kind 类型的任务并开始上报进度后取消它（在测试协程里调用）。
func cancelWhenRunning(t *testing.T, reg *taskreg.Registry, kind string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		for _, info := range reg.List() {
			if info.Kind == kind && info.Current > 0 {
				if !reg.Cancel(info.ID) {
					t.Fatalf("取消 %s 失败", info.ID)
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("没有等到 %s 任务的进度", kind)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestExportIsCancellable(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	seedBigTable(t, db, 300000)
	reg := taskreg.New(nil)
	svc := NewExportService(qsvc.store, qsvc.apps, reg)
	dir := t.TempDir()
	out := filepath.Join(dir, "big.csv")

	done := make(chan error, 1)
	go func() {
		_, err := svc.ExportTable(conn, "big", "csv", out)
		done <- err
	}()
	cancelWhenRunning(t, reg, "export")

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "已取消") {
			t.Fatalf("中止后应返回“已取消”，得到 %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("导出没有随取消结束")
	}
	if n := len(reg.List()); n != 0 {
		t.Errorf("任务结束后应注销，还剩 %d 个", n)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("中止后不应留下半截文件: %v", entries)
	}
}

func TestImportIsCancellableAndRollsBack(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	if _, err := db.Exec(`CREATE TABLE imp (id INTEGER, name TEXT)`); err != nil {
		t.Fatalf("准备表失败: %v", err)
	}
	csvPath := filepath.Join(t.TempDir(), "big.csv")
	f, err := os.Create(csvPath)
	if err != nil {
		t.Fatalf("创建 CSV 失败: %v", err)
	}
	w := bufio.NewWriter(f)
	w.WriteString("id,name\n")
	for i := 0; i < 200000; i++ {
		fmt.Fprintf(w, "%d,name%d\n", i, i)
	}
	w.Flush()
	f.Close()

	reg := taskreg.New(nil)
	svc := NewImportService(qsvc.store, reg)
	done := make(chan error, 1)
	go func() {
		_, err := svc.Import(conn, tabular.ImportRequest{
			Path: csvPath, Table: "imp", HasHeader: true, Mapping: []string{"id", "name"},
		})
		done <- err
	}()
	cancelWhenRunning(t, reg, "import")

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "已取消") {
			t.Fatalf("中止后应返回“已取消”，得到 %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("导入没有随取消结束")
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM imp`).Scan(&n); err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if n != 0 {
		t.Errorf("中止的导入应整体回滚，表里有 %d 行", n)
	}
	if left := len(reg.List()); left != 0 {
		t.Errorf("任务结束后应注销，还剩 %d 个", left)
	}
}

// 行数统计占着唯一连接时（这里用主连接上的未提交事务占住它），登记表里能看到并取消它；
// 取消的结果与被取代同样作废，不当成错误。
func TestCountIsCancellable(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	seedBigTable(t, db, 50000)
	reg := taskreg.New(nil)
	svc := NewDataService(qsvc.store, reg)

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.CountTableRows(conn, "big", "name", nil)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for len(reg.List()) == 0 {
		if time.Now().After(deadline) {
			_ = tx.Rollback()
			t.Fatal("行数统计没有登记为任务")
		}
		time.Sleep(2 * time.Millisecond)
	}
	info := reg.List()[0]
	if info.Kind != "count" {
		_ = tx.Rollback()
		t.Fatalf("任务类型应为 count，得到 %q", info.Kind)
	}
	reg.Cancel(info.ID)
	_ = tx.Rollback() // 放开连接，让被取消的统计返回

	select {
	case err := <-done:
		if !errors.Is(err, ErrSuperseded) {
			t.Errorf("被取消的统计应与被取代同样作废，得到 %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("行数统计没有随取消结束")
	}
	if left := len(reg.List()); left != 0 {
		t.Errorf("任务结束后应注销，还剩 %d 个", left)
	}
}

// 查询也登记在任务清单里：从登记表取消等同于查询页的「中止」。
func TestQueryIsCancellableFromRegistry(t *testing.T) {
	qsvc, conn, db := newQueryFixture(t)
	reg := taskreg.New(nil)
	svc := NewQueryService(qsvc.store, qsvc.apps, reg)

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.Execute(conn, "SELECT * FROM t")
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for len(reg.List()) == 0 {
		if time.Now().After(deadline) {
			_ = tx.Rollback()
			t.Fatal("查询没有登记为任务")
		}
		time.Sleep(2 * time.Millisecond)
	}
	reg.Cancel(reg.List()[0].ID)
	_ = tx.Rollback()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "中止") {
			t.Errorf("从登记表取消查询应提示已中止，得到 %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("查询没有随取消结束")
	}
}

func TestTaskServiceListsAndCancels(t *testing.T) {
	reg := taskreg.New(nil)
	svc := NewTaskService(reg)
	task, _ := reg.Start("export", "c1", "x", nil)
	list, err := svc.ListTasks()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListTasks = %v, %v", list, err)
	}
	if err := svc.CancelTask(task.ID()); err != nil {
		t.Errorf("CancelTask: %v", err)
	}
	if err := svc.CancelTask(task.ID()); err != nil {
		t.Errorf("重复取消应幂等，得到 %v", err)
	}
	if list, _ := svc.ListTasks(); len(list) != 1 || !list[0].Cancelling {
		t.Errorf("取消后任务应保留在清单里并标记为正在取消: %+v", list)
	}
	task.Done()
	if err := svc.CancelTask("nope"); err == nil {
		t.Errorf("取消不存在的任务应报错")
	}
}
