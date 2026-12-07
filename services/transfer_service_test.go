package services

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/repository"
)

// fkParentRe 提取建表语句里 REFERENCES 之后的父表名（裸名/双引号/方括号/反引号）。
var fkParentRe = regexp.MustCompile(`(?i)REFERENCES\s+("[^"]*"|\[[^\]]*\]|` + "`[^`]*`" + `|[A-Za-z_][A-Za-z0-9_$]*)`)

// newTransferFixture 建两个独立临时库（源/目标），返回传输服务与两个连接 ID。
func newTransferFixture(t *testing.T) (*TransferService, string, string, *sql.DB, *sql.DB, *repository.Store) {
	t.Helper()
	store := repository.NewStore()
	open := func(name, schema string) (string, *sql.DB) {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatalf("创建测试文件失败: %v", err)
		}
		info, err := store.Open(path, false, false)
		if err != nil {
			t.Fatalf("打开 %s 失败: %v", name, err)
		}
		db, _ := store.DB(info.ConnID)
		if schema != "" {
			if _, err := db.Exec(schema); err != nil {
				t.Fatalf("初始化 %s 失败: %v", name, err)
			}
		}
		return info.ConnID, db
	}
	srcConn, srcDB := open("src.db", `
		CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, score REAL, avatar BLOB);
		CREATE INDEX idx_users_name ON users(name);
		CREATE TABLE logs (msg TEXT, at TEXT);
		CREATE TRIGGER trg_users_log AFTER INSERT ON users BEGIN INSERT INTO logs(msg) VALUES ('new'); END;
		INSERT INTO users VALUES (1, '张三', 90.5, x'0102AB'), (2, '李四', NULL, NULL), (3, '王五', 70, x'');
	`)
	tgtConn, tgtDB := open("tgt.db", "")
	t.Cleanup(func() { _ = store.Close() })
	return NewTransferService(store, testTasks()), srcConn, tgtConn, srcDB, tgtDB, store
}

func TestTransferStructureAndData(t *testing.T) {
	svc, srcConn, tgtConn, srcDB, tgtDB, _ := newTransferFixture(t)

	req := domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: tgtConn, TargetTable: "users",
		IncludeData: true, IncludeIndexes: true, IncludeTriggers: true,
	}
	preview, err := svc.PreviewTransfer(req)
	if err != nil {
		t.Fatalf("预检失败: %v", err)
	}
	if preview.Blocked != "" {
		t.Fatalf("不应阻断: %s", preview.Blocked)
	}
	if preview.ColumnCount != 4 || preview.RowCount != 3 {
		t.Fatalf("列/行数错误: %+v", preview)
	}
	if len(preview.IndexDDLs) != 1 || len(preview.TriggerDDLs) != 1 {
		t.Fatalf("索引/触发器清单错误: %v %v", preview.IndexDDLs, preview.TriggerDDLs)
	}
	joined := strings.Join(preview.Warnings, "\n")
	if !strings.Contains(joined, "AUTOINCREMENT") || !strings.Contains(joined, "触发器") {
		t.Fatalf("缺少预期提示: %v", preview.Warnings)
	}

	result, err := svc.ApplyTransfer(req)
	if err != nil {
		t.Fatalf("传输失败: %v", err)
	}
	if result.RowsCopied != 3 {
		t.Fatalf("行数错误: %+v", result)
	}

	// 数据一致（含 NULL / BLOB / 空 BLOB / 浮点）
	var name string
	var score sql.NullFloat64
	var avatar []byte
	if err := tgtDB.QueryRow(`SELECT name, score, avatar FROM users WHERE id = 1`).Scan(&name, &score, &avatar); err != nil {
		t.Fatalf("读取目标失败: %v", err)
	}
	if name != "张三" || !score.Valid || score.Float64 != 90.5 || len(avatar) != 3 || avatar[0] != 0x01 {
		t.Fatalf("行 1 数据错误: %q %v %v", name, score, avatar)
	}
	if err := tgtDB.QueryRow(`SELECT score FROM users WHERE id = 2`).Scan(&score); err != nil || score.Valid {
		t.Fatalf("NULL 传输错误: %+v %v", score, err)
	}
	if err := tgtDB.QueryRow(`SELECT avatar FROM users WHERE id = 3`).Scan(&avatar); err != nil {
		t.Fatalf("空 BLOB 读取失败: %v", err)
	}
	// 注意：modernc 驱动把空 BLOB 扫成 nil，长度为 0 即正确
	if len(avatar) != 0 {
		t.Fatalf("空 BLOB 错误: %v", avatar)
	}

	// 索引与触发器连带
	var idxCount, trgCount int
	tgtDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_users_name'`).Scan(&idxCount)
	tgtDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='trigger' AND name='trg_users_log'`).Scan(&trgCount)
	if idxCount != 1 || trgCount != 1 {
		t.Fatalf("索引/触发器未传输: %d %d", idxCount, trgCount)
	}
	// 触发器在目标库生效（其 body 引用的 logs 表需先存在——SQLite 建触发器
	// 时不校验 body 引用的表，只在执行时才报错）
	if _, err := tgtDB.Exec(`CREATE TABLE logs (msg TEXT, at TEXT)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if _, err := tgtDB.Exec(`INSERT INTO users (name) VALUES ('新')`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	var logCount int
	tgtDB.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&logCount)
	if logCount != 1 {
		t.Fatalf("触发器未生效: %d", logCount)
	}
	// 大整数精度（与 ① 联动）：传输不受 JSON 编码影响，直接驱动值拷贝
	if _, err := srcDB.Exec(`INSERT INTO users VALUES (9223372036854775807, '大', 1, NULL)`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	req2 := domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: tgtConn, TargetTable: "users_big",
		IncludeData: true,
	}
	if _, err := svc.ApplyTransfer(req2); err != nil {
		t.Fatalf("二次传输失败: %v", err)
	}
	var big int64
	if err := tgtDB.QueryRow(`SELECT id FROM users_big WHERE name = '大'`).Scan(&big); err != nil || big != 9223372036854775807 {
		t.Fatalf("大整数传输错误: %d %v", big, err)
	}
}

func TestTransferStructureOnly(t *testing.T) {
	svc, srcConn, tgtConn, _, tgtDB, _ := newTransferFixture(t)

	result, err := svc.ApplyTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: tgtConn, TargetTable: "users_empty",
		IncludeData: false, IncludeIndexes: true, IncludeTriggers: false,
	})
	if err != nil {
		t.Fatalf("仅结构传输失败: %v", err)
	}
	if result.RowsCopied != 0 {
		t.Fatalf("仅结构不应有行: %+v", result)
	}
	var n int
	if err := tgtDB.QueryRow(`SELECT COUNT(*) FROM users_empty`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("目标应为空表: %d %v", n, err)
	}
	// 目标表 DDL 与源一致（表名已改写）
	var ddl string
	if err := tgtDB.QueryRow(`SELECT sql FROM sqlite_master WHERE name='users_empty'`).Scan(&ddl); err != nil ||
		!strings.Contains(ddl, `"users_empty"`) || !strings.Contains(ddl, "AUTOINCREMENT") {
		t.Fatalf("目标 DDL 错误: %q %v", ddl, err)
	}
}

func TestTransferBlockedAndRollback(t *testing.T) {
	svc, srcConn, tgtConn, _, tgtDB, _ := newTransferFixture(t)

	// 目标同名冲突（先在目标库建同名表）
	if _, err := tgtDB.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	preview, err := svc.PreviewTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: tgtConn, TargetTable: "users",
	})
	if err != nil {
		t.Fatalf("预检失败: %v", err)
	}
	if preview.Blocked == "" || !strings.Contains(preview.Blocked, "同名") {
		t.Fatalf("同名应阻断: %q", preview.Blocked)
	}

	// 源对象不是表
	if _, err := svc.PreviewTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "idx_users_name",
		TargetConnID: tgtConn, TargetTable: "x",
	}); err == nil {
		t.Fatal("非表对象应报错")
	}

	// 传输失败整体回滚：目标库已存在同名索引（挂在别的表上）→
	// CREATE INDEX idx_users_name 失败 → 整体回滚，不残留表/数据
	if _, err := tgtDB.Exec(`CREATE TABLE other (name TEXT)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if _, err := tgtDB.Exec(`CREATE INDEX idx_users_name ON other(name)`); err != nil {
		t.Fatalf("建索引失败: %v", err)
	}
	var tableCount int
	tgtDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&tableCount)
	if _, err := svc.ApplyTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: tgtConn, TargetTable: "rb_target",
		IncludeData: true, IncludeIndexes: true, IncludeTriggers: true,
	}); err == nil {
		t.Fatal("索引名冲突应失败")
	}
	var after int
	tgtDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&after)
	if after != tableCount {
		t.Fatalf("失败后应整体回滚: before=%d after=%d", tableCount, after)
	}
	var rowCount int
	tgtDB.QueryRow(`SELECT COUNT(*) FROM rb_target`).Scan(&rowCount) // 表不应存在
	_ = rowCount
}

func TestTransferSameConnectionRejected(t *testing.T) {
	svc, srcConn, _, _, _, _ := newTransferFixture(t)

	// 同连接传输必须拒绝：目标事务会占住唯一连接（SetMaxOpenConns(1)），
	// 读源数据会死锁；同库复制表走 SQL 页
	if _, err := svc.PreviewTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: srcConn, TargetTable: "users_copy",
	}); err == nil || !strings.Contains(err.Error(), "同一连接") {
		t.Fatalf("同连接应拒绝: %v", err)
	}
	if _, err := svc.ApplyTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: srcConn, TargetTable: "users_copy",
		IncludeData: true,
	}); err == nil {
		t.Fatal("同连接 Apply 应拒绝")
	}
}

// 回归（P3-26）：外键父表在目标库不存在时，预检说「复制数据将失败」，实际传输期间目标侧
// 关闭了外键约束，数据照常复制成功，只是留下悬空引用——之后在目标库改动本表直接报
// "no such table: main.users"。带数据传输必须在预检期阻断并说明出路；仅传结构可以，给提示。
func TestTransferForeignKeyParentMissing(t *testing.T) {
	svc, srcConn, tgtConn, srcDB, tgtDB, _ := newTransferFixture(t)
	if _, err := srcDB.Exec(`CREATE TABLE child (id INTEGER PRIMARY KEY, uid INT REFERENCES users(id));
		INSERT INTO child VALUES (1, 1), (2, 2)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}

	req := domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "child",
		TargetConnID: tgtConn, TargetTable: "child", IncludeData: true,
	}
	preview, err := svc.PreviewTransfer(req)
	if err != nil {
		t.Fatalf("预检失败: %v", err)
	}
	if preview.Blocked == "" || !strings.Contains(preview.Blocked, "users") || !strings.Contains(preview.Blocked, "被引用表") {
		t.Fatalf("父表缺失时带数据传输应阻断并说明出路: blocked=%q warnings=%v", preview.Blocked, preview.Warnings)
	}
	// Apply 同样拒绝，目标库不留任何对象
	if _, err := svc.ApplyTransfer(req); err == nil || !strings.Contains(err.Error(), "users") {
		t.Fatalf("Apply 应拒绝并指出缺失的表: %v", err)
	}
	var objects int
	if err := tgtDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'`).Scan(&objects); err != nil || objects != 0 {
		t.Fatalf("被拒绝的传输不应在目标库留下对象: %d %v", objects, err)
	}

	// 仅传结构：允许，但提示先传输被引用表
	req.IncludeData = false
	preview, err = svc.PreviewTransfer(req)
	if err != nil {
		t.Fatalf("预检失败: %v", err)
	}
	joined := strings.Join(preview.Warnings, "\n")
	if preview.Blocked != "" || !strings.Contains(joined, "users") || !strings.Contains(joined, "被引用表") {
		t.Fatalf("仅传结构应放行并提示: blocked=%q warnings=%v", preview.Blocked, preview.Warnings)
	}
}

// 回归（P3-26）：自引用外键的父表就是这张表自己——同名传输不该报父表缺失；改名传输时
// REFERENCES 子句必须跟着改名，否则目标库里的外键指向不存在的旧表名。
func TestTransferSelfReference(t *testing.T) {
	svc, srcConn, tgtConn, srcDB, tgtDB, _ := newTransferFixture(t)
	if _, err := srcDB.Exec(`CREATE TABLE emp (
		id INTEGER PRIMARY KEY, mgr INT REFERENCES emp(id), deputy INT REFERENCES "emp" (id));
		INSERT INTO emp VALUES (1, NULL, NULL), (2, 1, 3), (3, 1, 2)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	// 行 2 引用行 3：按 rowid 顺序复制时父行晚于子行写入，靠关闭外键 + 提交前检查兜底

	for _, target := range []string{"emp", "staff"} {
		req := domain.TransferRequest{
			SourceConnID: srcConn, SourceTable: "emp",
			TargetConnID: tgtConn, TargetTable: target, IncludeData: true,
		}
		preview, err := svc.PreviewTransfer(req)
		if err != nil {
			t.Fatalf("预检失败: %v", err)
		}
		if joined := strings.Join(preview.Warnings, "\n"); preview.Blocked != "" || strings.Contains(joined, "不存在") {
			t.Fatalf("自引用不是父表缺失: blocked=%q warnings=%v", preview.Blocked, preview.Warnings)
		}
		result, err := svc.ApplyTransfer(req)
		if err != nil || result.RowsCopied != 3 || result.FKViolations != 0 {
			t.Fatalf("自引用表传输（→ %s）结果异常: %+v err=%v", target, result, err)
		}
		var ddl string
		if err := tgtDB.QueryRow(`SELECT sql FROM sqlite_master WHERE name = ?`, target).Scan(&ddl); err != nil {
			t.Fatalf("读取目标 DDL 失败: %v", err)
		}
		// SQLite 保存的是建表 SQL 文本：同名传输保持原文，改名传输两处自引用都指向新表名
		var refs []string
		for _, m := range fkParentRe.FindAllStringSubmatch(ddl, -1) {
			refs = append(refs, strings.Trim(m[1], "\"`[]"))
		}
		if len(refs) != 2 || !strings.EqualFold(refs[0], target) || !strings.EqualFold(refs[1], target) {
			t.Fatalf("自引用外键应全部指向目标表名 %s: %v；DDL: %s", target, refs, ddl)
		}
		var violations int
		if err := tgtDB.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check(?)`, target).Scan(&violations); err != nil || violations != 0 {
			t.Fatalf("目标表不应有外键违例: %d %v", violations, err)
		}
		// 目标库外键约束已恢复：引用不存在的父行会被拒绝
		if _, err := tgtDB.Exec(`INSERT INTO ` + target + ` (id, mgr) VALUES (9, 42)`); err == nil {
			t.Fatalf("目标库的外键约束应在传输后生效: %s", target)
		}
	}
}

// 回归（P3-26）：父表存在但缺少被引用的行（或源库自身就带着违例）时预检无从提示，
// 传输在提交前清点违例并如实上报，而不是静默留下悬空引用。
func TestTransferReportsForeignKeyViolations(t *testing.T) {
	svc, srcConn, tgtConn, srcDB, tgtDB, _ := newTransferFixture(t)
	if _, err := srcDB.Exec(`CREATE TABLE child (id INTEGER PRIMARY KEY, uid INT REFERENCES users(id));
		PRAGMA foreign_keys = OFF;
		INSERT INTO child VALUES (1, 1), (2, 2), (3, 7);
		PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if _, err := tgtDB.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY); INSERT INTO users VALUES (1), (2)`); err != nil {
		t.Fatalf("准备目标库失败: %v", err)
	}

	req := domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "child",
		TargetConnID: tgtConn, TargetTable: "child", IncludeData: true,
	}
	preview, err := svc.PreviewTransfer(req)
	if err != nil {
		t.Fatalf("预检失败: %v", err)
	}
	if preview.Blocked != "" || strings.Contains(strings.Join(preview.Warnings, "\n"), "不存在") {
		t.Fatalf("父表存在时不应按父表缺失处理: blocked=%q warnings=%v", preview.Blocked, preview.Warnings)
	}
	result, err := svc.ApplyTransfer(req)
	if err != nil || result.RowsCopied != 3 || result.FKViolations != 1 {
		t.Fatalf("应复制成功并报告 1 处悬空引用: %+v err=%v", result, err)
	}

	// 数据完整时不上报
	if _, err := tgtDB.Exec(`INSERT INTO users VALUES (7)`); err != nil {
		t.Fatalf("准备目标库失败: %v", err)
	}
	result, err = svc.ApplyTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "child",
		TargetConnID: tgtConn, TargetTable: "child2", IncludeData: true,
	})
	if err != nil || result.RowsCopied != 3 || result.FKViolations != 0 {
		t.Fatalf("数据完整时不应上报违例: %+v err=%v", result, err)
	}
}

// 回归（P3-26）：SQLite 的标识符不区分 ASCII 大小写。目标库已有 USERS 时，传输 users 应判定
// 同名冲突（否则到 CREATE TABLE 才报 SQLite 原始错误）；外键父表 users 在目标库里叫 USERS
// 也不算缺失。
func TestTransferNameChecksIgnoreCase(t *testing.T) {
	svc, srcConn, tgtConn, srcDB, tgtDB, _ := newTransferFixture(t)
	if _, err := srcDB.Exec(`CREATE TABLE child (id INTEGER PRIMARY KEY, uid INT REFERENCES users(id));
		INSERT INTO child VALUES (1, 1)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if _, err := tgtDB.Exec(`CREATE TABLE USERS (id INTEGER PRIMARY KEY); INSERT INTO USERS VALUES (1)`); err != nil {
		t.Fatalf("准备目标库失败: %v", err)
	}

	preview, err := svc.PreviewTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "child",
		TargetConnID: tgtConn, TargetTable: "child", IncludeData: true,
	})
	if err != nil || preview.Blocked != "" {
		t.Fatalf("父表 USERS 满足外键，不应阻断: blocked=%q err=%v", preview.Blocked, err)
	}
	result, err := svc.ApplyTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "child",
		TargetConnID: tgtConn, TargetTable: "child", IncludeData: true,
	})
	if err != nil || result.FKViolations != 0 {
		t.Fatalf("传输结果异常: %+v err=%v", result, err)
	}

	preview, err = svc.PreviewTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: tgtConn, TargetTable: "users", IncludeData: true,
	})
	if err != nil {
		t.Fatalf("预检失败: %v", err)
	}
	if preview.Blocked == "" || !strings.Contains(preview.Blocked, "同名") {
		t.Fatalf("同名冲突应不区分大小写: blocked=%q", preview.Blocked)
	}
}

// 回归（P2-20）：传输到不同的表名且连带触发器时必然失败——ON 子句的改写规则要求表名后
// 紧跟左括号（这是索引的形态），触发器的 `ON <表>` 后面没有括号，永远匹配不上，
// 整个传输回滚并报"触发器 DDL 无法改写目标表名"。
func TestTransferRenamesTableWithTriggers(t *testing.T) {
	svc, srcConn, tgtConn, _, tgtDB, _ := newTransferFixture(t)

	result, err := svc.ApplyTransfer(domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: tgtConn, TargetTable: "members",
		IncludeData: true, IncludeIndexes: true, IncludeTriggers: true,
	})
	if err != nil {
		t.Fatalf("改表名传输（连带触发器）失败: %v", err)
	}
	if result.RowsCopied != 3 {
		t.Fatalf("行数错误: %+v", result)
	}
	var trgSQL, idxSQL string
	if err := tgtDB.QueryRow(`SELECT sql FROM sqlite_master WHERE type='trigger' AND name='trg_users_log'`).Scan(&trgSQL); err != nil {
		t.Fatalf("读取目标触发器失败: %v", err)
	}
	if err := tgtDB.QueryRow(`SELECT sql FROM sqlite_master WHERE type='index' AND name='idx_users_name'`).Scan(&idxSQL); err != nil {
		t.Fatalf("读取目标索引失败: %v", err)
	}
	if !strings.Contains(trgSQL, `ON "members" BEGIN`) || !strings.Contains(idxSQL, `ON "members"(`) {
		t.Fatalf("触发器/索引应指向新表名:\n%s\n%s", trgSQL, idxSQL)
	}

	// 触发器挂在 members 上：往 members 插入会触发
	if _, err := tgtDB.Exec(`CREATE TABLE logs (msg TEXT, at TEXT)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if _, err := tgtDB.Exec(`INSERT INTO members (name) VALUES ('新')`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	var logCount int
	tgtDB.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&logCount)
	if logCount != 1 {
		t.Fatalf("触发器未挂到新表上: logs 行数 %d", logCount)
	}
}

// 体验优化 8：预览展示的是目标侧将执行的语句（表名已改写），而不只是源表原文——
// 改名传输时 REFERENCES / ON 子句都会变，用户应该提前看到。
func TestTransferPreviewShowsTargetDDL(t *testing.T) {
	svc, srcConn, tgtConn, _, _, _ := newTransferFixture(t)
	req := domain.TransferRequest{
		SourceConnID: srcConn, SourceTable: "users",
		TargetConnID: tgtConn, TargetTable: "members",
		IncludeData: true, IncludeIndexes: true, IncludeTriggers: true,
	}
	p, err := svc.PreviewTransfer(req)
	if err != nil || p.Blocked != "" {
		t.Fatalf("预检失败: blocked=%q err=%v", p.Blocked, err)
	}
	if !strings.Contains(p.TargetCreateDDL, `CREATE TABLE "members"`) || strings.Contains(p.TargetCreateDDL, "users") {
		t.Errorf("目标建表语句应改成新表名，得到:\n%s", p.TargetCreateDDL)
	}
	if len(p.TargetIndexDDLs) != 1 || !strings.Contains(p.TargetIndexDDLs[0], `ON "members"(`) {
		t.Errorf("目标索引语句应指向新表名，得到 %v", p.TargetIndexDDLs)
	}
	if len(p.TargetTriggerDDLs) != 1 || !strings.Contains(p.TargetTriggerDDLs[0], `ON "members" BEGIN`) {
		t.Errorf("目标触发器语句应指向新表名，得到 %v", p.TargetTriggerDDLs)
	}

	// 没勾选连带的对象不出现在目标语句里
	req.IncludeTriggers = false
	if p, err = svc.PreviewTransfer(req); err != nil || len(p.TargetTriggerDDLs) != 0 || len(p.TargetIndexDDLs) != 1 {
		t.Errorf("取消连带触发器后目标语句里不应有触发器: %+v err=%v", p, err)
	}

	// 同名传输：目标语句与源原文一致（表名统一写成带引号的形式，这正是将要执行的语句）
	req.TargetTable = "users"
	req.IncludeTriggers = true
	if p, err = svc.PreviewTransfer(req); err != nil || p.TargetCreateDDL != `CREATE TABLE "users" (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, score REAL, avatar BLOB)` ||
		len(p.TargetIndexDDLs) != 1 || p.TargetIndexDDLs[0] != p.IndexDDLs[0] || len(p.TargetTriggerDDLs) != 1 || p.TargetTriggerDDLs[0] != p.TriggerDDLs[0] {
		t.Errorf("同名传输时目标语句应与源原文一致: %+v err=%v", p, err)
	}
}
