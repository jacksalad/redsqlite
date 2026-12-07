package services

import (
	"strings"
	"testing"
)

// SQL 页单条执行 BEGIN 之后连接就停在事务里：之后的修改（含网格里的编辑）都并入这个事务，
// 随后的 ROLLBACK 会把它们一起撤掉，事务期间别的程序也写不了这个库。执行结果必须把
// "现在是否在事务里"带给界面，否则用户看不见自己开着事务。
func TestExecuteReportsManualTransaction(t *testing.T) {
	qs, connID, _ := newQueryFixture(t)
	state := func(sql string) bool {
		t.Helper()
		res, err := qs.Execute(connID, sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return res.InTransaction
	}

	if state("INSERT INTO log VALUES ('before')") {
		t.Fatal("普通语句不应报告在事务里")
	}
	if !state("BEGIN") {
		t.Fatal("BEGIN 之后应报告在事务里")
	}
	if !state("INSERT INTO log VALUES ('in-tx')") {
		t.Fatal("事务里的普通语句应继续报告在事务里")
	}
	if state("COMMIT") {
		t.Fatal("COMMIT 之后不应再报告在事务里")
	}
	if !state("  -- 开启事务\nBEGIN IMMEDIATE") {
		t.Fatal("带注释的 BEGIN 同样开启事务")
	}
	if state("ROLLBACK") {
		t.Fatal("ROLLBACK 之后不应再报告在事务里")
	}
	if !state("SAVEPOINT sp1") {
		t.Fatal("不在事务里时 SAVEPOINT 会开启一个事务")
	}
	if !state("ROLLBACK TO sp1") {
		t.Fatal("ROLLBACK TO 只退到保存点，事务还在")
	}
	if state("ROLLBACK") {
		t.Fatal("ROLLBACK 之后不应再报告在事务里")
	}
	if !state("BEGIN") {
		t.Fatal("BEGIN 之后应报告在事务里")
	}
	if state("END") {
		t.Fatal("END 等同 COMMIT")
	}
}

// 执行失败时用报错原文纠正推算：重复 BEGIN 说明本来就在事务里，"没有活动的事务"说明事务已经没了
// （比如最外层 SAVEPOINT 被 RELEASE、触发器 RAISE(ROLLBACK) 之后）。
func TestManualTransactionStateCorrectedByErrors(t *testing.T) {
	qs, connID, _ := newQueryFixture(t)
	current := func() bool {
		t.Helper()
		res, err := qs.Execute(connID, "SELECT 1")
		if err != nil {
			t.Fatalf("SELECT 1: %v", err)
		}
		return res.InTransaction
	}

	// 没有 BEGIN 时 SAVEPOINT 开启事务；RELEASE 最外层的保存点等于提交。
	// 推算不知道保存点的层级，RELEASE 之后仍按"在事务里"报——靠下一条报错纠正
	if res, err := qs.Execute(connID, "SAVEPOINT sp"); err != nil || !res.InTransaction {
		t.Fatalf("SAVEPOINT 之后应在事务里: res=%+v err=%v", res, err)
	}
	if res, err := qs.Execute(connID, "RELEASE sp"); err != nil || !res.InTransaction {
		t.Fatalf("RELEASE 之后推算仍认为在事务里（已知偏差）: res=%+v err=%v", res, err)
	}
	if _, err := qs.Execute(connID, "COMMIT"); err == nil || !strings.Contains(err.Error(), "no transaction is active") {
		t.Fatalf("最外层保存点释放后不应再有事务，COMMIT 应失败，得到: %v", err)
	}
	if current() {
		t.Fatal("COMMIT 报「没有活动的事务」之后应纠正为不在事务里")
	}

	// 重复 BEGIN
	if _, err := qs.Execute(connID, "BEGIN"); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	if _, err := qs.Execute(connID, "BEGIN"); err == nil || !strings.Contains(err.Error(), "within a transaction") {
		t.Fatalf("重复 BEGIN 应失败，得到: %v", err)
	}
	if !current() {
		t.Fatal("重复 BEGIN 失败说明仍在事务里")
	}
	if _, err := qs.Execute(connID, "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK: %v", err)
	}
	if current() {
		t.Fatal("ROLLBACK 之后不应再报告在事务里")
	}

	// ON CONFLICT ROLLBACK 让语句失败时连事务一起回滚
	if _, err := qs.Execute(connID, "BEGIN"); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	if _, err := qs.Execute(connID, "INSERT OR ROLLBACK INTO t (id) VALUES (1)"); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := qs.Execute(connID, "INSERT OR ROLLBACK INTO t (id) VALUES (1)"); err == nil {
		t.Fatal("主键冲突应失败")
	}
	if current() {
		t.Fatal("abort due to ROLLBACK 会连事务一起回滚，之后不应报告在事务里")
	}

	// （旧式写法 "ON CONFLICT ROLLBACK" 在当前 SQLite 上是语法错误，只有 INSERT/UPDATE OR ROLLBACK 有效）

	// 普通的约束冲突（ABORT）只撤销这一条语句，事务还在
	if _, err := qs.Execute(connID, "BEGIN"); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	if _, err := qs.Execute(connID, "INSERT INTO t (id) VALUES (3)"); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := qs.Execute(connID, "INSERT INTO t (id) VALUES (3)"); err == nil {
		t.Fatal("主键冲突应失败")
	}
	if !current() {
		t.Fatal("普通约束冲突不应结束事务")
	}
	if _, err := qs.Execute(connID, "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK: %v", err)
	}
}

// 事务开着时多语句执行会被自己的 BEGIN 挡住，事务状态保持不变。
func TestManualTransactionSurvivesFailedBatch(t *testing.T) {
	qs, connID, _ := newQueryFixture(t)
	if _, err := qs.Execute(connID, "BEGIN"); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	if _, err := qs.ExecuteBatch(connID, "INSERT INTO log VALUES ('a'); INSERT INTO log VALUES ('b');"); err == nil {
		t.Fatal("事务里不应还能执行多语句")
	}
	res, err := qs.Execute(connID, "SELECT 1")
	if err != nil {
		t.Fatalf("SELECT 1: %v", err)
	}
	if !res.InTransaction {
		t.Fatal("多语句执行失败不应改变事务状态")
	}
	if _, err := qs.Execute(connID, "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK: %v", err)
	}
}
