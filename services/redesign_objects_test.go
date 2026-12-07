package services

import (
	"strings"
	"testing"
)

// 体验优化 8：重建预览列出会被重建的索引/触发器，并支持删除现有外键。

// 回归：以前现有外键只能原样保留，想删一个外键得去 SQL 页手工重建整张表。
func TestRedesignDropForeignKey(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`
		CREATE TABLE parent (id INTEGER PRIMARY KEY);
		INSERT INTO parent VALUES (1), (2);
		CREATE TABLE pair (k1 INTEGER, k2 INTEGER, PRIMARY KEY (k1, k2));
		INSERT INTO pair VALUES (1, 1);
		CREATE TABLE child (
			id INTEGER PRIMARY KEY,
			code TEXT NOT NULL,
			pa INTEGER REFERENCES parent(id) ON DELETE CASCADE,
			a INTEGER,
			b INTEGER,
			UNIQUE (code),
			FOREIGN KEY (a, b) REFERENCES pair(k1, k2)
		);
		INSERT INTO child VALUES (1, 'c1', 1, 1, 1), (2, 'c2', 2, 1, 1);`); err != nil {
		t.Fatalf("准备失败: %v", err)
	}

	// 不删外键时，外键列不能删除（原有保护）
	rd := keepAllColumns(t, svc, conn, "child")
	for i := range rd.Columns {
		if rd.Columns[i].Name == "pa" {
			rd.Columns[i].Drop = true
		}
	}
	if preview, err := svc.PreviewTableRedesign(conn, rd); err != nil || !strings.Contains(preview.Blocked, "外键列") {
		t.Fatalf("删除外键列应在预览期阻断: blocked=%q err=%v", preview.Blocked, err)
	}

	// 声明删除这个外键后，外键列可以一起删除。编号以 foreign_key_list 为准（列级约束与
	// 表级约束谁先编号不由书写顺序决定），先查出来
	fkList, err := svc.GetTableForeignKeys(conn, "child")
	if err != nil {
		t.Fatalf("读取外键失败: %v", err)
	}
	parentFK := -1
	for _, fk := range fkList {
		if fk.RefTable == "parent" {
			parentFK = fk.ID
		}
	}
	if parentFK < 0 {
		t.Fatalf("没找到指向 parent 的外键: %+v", fkList)
	}
	rd.DropForeignKeyIDs = []int{parentFK}
	preview, err := svc.PreviewTableRedesign(conn, rd)
	if err != nil || preview.Blocked != "" {
		t.Fatalf("删外键 + 删列的重建应可预览: blocked=%q err=%v", preview.Blocked, err)
	}
	if len(preview.RemovedForeignKeys) != 1 || !strings.Contains(preview.RemovedForeignKeys[0], "parent") {
		t.Errorf("预览应列出被删除的外键，得到 %v", preview.RemovedForeignKeys)
	}
	createTable := strings.Join(preview.SQL, "\n")
	if strings.Contains(createTable, "REFERENCES \"parent\"") {
		t.Errorf("新表定义里不应再有被删除的外键:\n%s", createTable)
	}
	if !strings.Contains(createTable, "FOREIGN KEY (\"a\", \"b\")") {
		t.Errorf("没声明删除的复合外键应保留:\n%s", createTable)
	}
	if err := svc.ApplyTableRedesign(conn, rd); err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	fks, err := svc.GetTableForeignKeys(conn, "child")
	if err != nil {
		t.Fatalf("读取外键失败: %v", err)
	}
	var ids []int
	for _, fk := range fks {
		ids = append(ids, fk.ID)
		if fk.Column == "pa" || fk.RefTable == "parent" {
			t.Errorf("重建后不应再有指向 parent 的外键: %+v", fk)
		}
	}
	if len(ids) == 0 {
		t.Errorf("复合外键应保留，得到空列表")
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM child`).Scan(&n); err != nil || n != 2 {
		t.Errorf("数据应保留: n=%d err=%v", n, err)
	}

	// 复合外键同样可以删除（按 foreign_key_list 的 id）
	rd = keepAllColumns(t, svc, conn, "child")
	rd.DropForeignKeyIDs = []int{ids[0]}
	if preview, err := svc.PreviewTableRedesign(conn, rd); err != nil || preview.Blocked != "" || len(preview.RemovedForeignKeys) != 1 {
		t.Errorf("删除复合外键应可预览: blocked=%q removed=%v err=%v", preview.Blocked, preview.RemovedForeignKeys, err)
	}

	// 不存在的外键编号：阻断而不是悄悄忽略（前端传来的编号可能来自过期的结构）
	rd = keepAllColumns(t, svc, conn, "child")
	rd.DropForeignKeyIDs = []int{99}
	if preview, err := svc.PreviewTableRedesign(conn, rd); err != nil || !strings.Contains(preview.Blocked, "不存在") {
		t.Errorf("未知外键编号应阻断: blocked=%q err=%v", preview.Blocked, err)
	}
}

// 预览把"先删后建"的索引与触发器单独列出来：它们混在一长串重建语句里，用户看不出哪些会被重建、定义有没有变。
func TestRedesignPreviewListsRebuiltObjects(t *testing.T) {
	svc, conn := newRedesignStore(t)
	db, _ := svc.store.DB(conn)
	if _, err := db.Exec(`
		CREATE TABLE ord8 (id INTEGER PRIMARY KEY, no TEXT NOT NULL UNIQUE, amount REAL, user_id INTEGER);
		INSERT INTO ord8 VALUES (1, 'a', 1.5, 7);
		CREATE INDEX idx_ord8_user ON ord8(user_id);
		CREATE TRIGGER ord8_audit8 AFTER INSERT ON ord8 BEGIN INSERT INTO audit8 VALUES (new.id); END;
		CREATE TABLE audit8 (oid INTEGER);
		CREATE TABLE usr8 (id INTEGER PRIMARY KEY);
		CREATE TRIGGER usr8_purge AFTER DELETE ON usr8 BEGIN DELETE FROM ord8 WHERE user_id = old.id; END;
	`); err != nil {
		t.Fatalf("准备失败: %v", err)
	}

	preview, err := svc.PreviewTableRedesign(conn, keepAllColumns(t, svc, conn, "ord8"))
	if err != nil || preview.Blocked != "" {
		t.Fatalf("预览失败: blocked=%q err=%v", preview.Blocked, err)
	}
	var names []string
	for _, idx := range preview.Indexes {
		names = append(names, idx.Name)
		if !strings.HasPrefix(idx.SQL, "CREATE ") {
			t.Errorf("索引 %s 应带建索引语句，得到 %q", idx.Name, idx.SQL)
		}
	}
	// idx_ord8_user 按原文重建；UNIQUE (no) 约束重建成命名的唯一索引（带说明）
	if len(preview.Indexes) != 2 || names[0] != "idx_ord8_user" || !strings.Contains(names[1], "ord8") {
		t.Errorf("应列出 2 个重建的索引（普通索引 + 唯一约束生成的），得到 %+v", preview.Indexes)
	}
	if preview.Indexes[0].Note != "" || preview.Indexes[1].Note == "" {
		t.Errorf("唯一约束生成的索引应带说明: %+v", preview.Indexes)
	}
	// 本表的触发器 + 其他表上引用本表的触发器
	triggerNames := []string{}
	for _, tr := range preview.Triggers {
		triggerNames = append(triggerNames, tr.Name)
		if !strings.Contains(tr.SQL, "CREATE TRIGGER") {
			t.Errorf("触发器 %s 应带定义语句，得到 %q", tr.Name, tr.SQL)
		}
	}
	if len(triggerNames) != 2 || triggerNames[0] != "ord8_audit8" || triggerNames[1] != "usr8_purge" {
		t.Errorf("应列出本表与引用本表的 2 个触发器，得到 %v", triggerNames)
	}
	// 列出来的语句与真正执行的语句一致
	all := strings.Join(preview.SQL, "\n")
	for _, idx := range preview.Indexes {
		if !strings.Contains(all, idx.SQL) {
			t.Errorf("列出的索引语句应出现在重建语句里: %s", idx.SQL)
		}
	}
}
