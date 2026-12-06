package sqliteutil

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"  SELECT 1;  ", "SELECT 1"},
		{"-- comment\nSELECT 1", "SELECT 1"},
		{"/* c */ DELETE FROM t ;;", "DELETE FROM t"},
		{"SELECT '--not comment';", "SELECT '--not comment'"},
		{"SELECT 1;;;", "SELECT 1"},
		{"", ""},
	}
	for _, c := range cases {
		if got := Normalize(c.in); got != c.want {
			t.Errorf("Normalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		in   string
		want SQLKind
	}{
		{"SELECT * FROM t", KindQuery},
		{"  -- x\nselect 1", KindQuery},
		{"WITH c AS (SELECT 1) SELECT * FROM c", KindQuery},
		{"PRAGMA table_info(users)", KindQuery},
		{"EXPLAIN SELECT 1", KindQuery},
		{"INSERT INTO t VALUES (1)", KindExec},
		{"update t set a=1", KindExec},
		{"DELETE FROM t", KindExec},
		{"CREATE TABLE t(a)", KindExec},
		// WITH 之后的写入语句同样是写入：按查询执行会改了数据，前端却不按写入反馈/刷新
		{"WITH c AS (SELECT 1) DELETE FROM t", KindExec},
		{"WITH c AS (SELECT 1) UPDATE t SET a=1 WHERE 1", KindExec},
		{"WITH c AS (SELECT 1) INSERT INTO t VALUES (1)", KindExec},
		{"WITH c AS (SELECT 1) REPLACE INTO t VALUES (1)", KindExec},
		{"WITH a AS (SELECT 1), b AS (SELECT 2) DELETE FROM t", KindExec},
		{"WITH c AS (SELECT 1) VALUES (1)", KindQuery},
		// 写入语句带 RETURNING 时有结果集返回：执行上要走查询路径
		{"INSERT INTO t VALUES (1) RETURNING id", KindQuery},
		{"WITH c AS (SELECT 1) UPDATE t SET a = 1 RETURNING *", KindQuery},
		{"DELETE FROM t WHERE id = 1", KindExec},
		// 子查询里的 WITH 不是语句级 CTE
		{"SELECT * FROM (WITH z AS (SELECT 1) SELECT * FROM z)", KindQuery},
		// CTE 括号不闭合：语句无效
		{"WITH c AS (SELECT 1", KindInvalid},
		{"", KindInvalid},
	}
	for _, c := range cases {
		if got := Classify(c.in); got != c.want {
			t.Errorf("Classify(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestCountStatements(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"SELECT 1", 1},
		{"SELECT 1;", 1},
		{"SELECT 1; SELECT 2", 2},
		{"SELECT ';' ; SELECT 2", 2},                 // 字符串内分号
		{"SELECT a\"b;c\" FROM t; DELETE FROM t", 2}, // 引号标识符内分号
		{"-- a; b\nSELECT 1", 1},                     // 注释内分号
		{"/* ; */ SELECT 1;", 1},
		{"", 0},
		{";;;", 0},
	}
	for _, c := range cases {
		if got := CountStatements(c.in); got != c.want {
			t.Errorf("CountStatements(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestValidateSingle(t *testing.T) {
	if _, err := ValidateSingle("SELECT 1; DELETE FROM t"); !errors.Is(err, ErrMultipleStatements) {
		t.Fatalf("应报多语句错误，实际: %v", err)
	}
	if _, err := ValidateSingle("  -- only comment\n"); !errors.Is(err, ErrEmptySQL) {
		t.Fatalf("应报空 SQL 错误，实际: %v", err)
	}
	if s, err := ValidateSingle(" select 1 ; "); err != nil || s != "select 1" {
		t.Fatalf("ValidateSingle 合法输入失败: %q, %v", s, err)
	}
}

func TestAnalyzeDangerous(t *testing.T) {
	cases := []struct {
		in       string
		danger   bool
		contains string
	}{
		{"DROP TABLE users", true, "DROP"},
		{"DELETE FROM users WHERE id = 1", true, "删除"},
		{"DELETE FROM users", true, "WHERE"}, // 无 WHERE
		{"UPDATE users SET a = 1", true, "WHERE"},
		{"UPDATE users SET a = 1 WHERE id = 2", false, ""},
		// 子查询里的 WHERE 不能算顶层条件：仍须提示整表更新
		{"UPDATE t SET x = (SELECT 1 WHERE 1=1)", true, "WHERE"},
		// 字符串字面量里的 WHERE 同理
		{"UPDATE t SET note = 'the where clause'", true, "WHERE"},
		{"SELECT * FROM users", false, ""},
		{"VACUUM", true, "VACUUM"},
		{"ALTER TABLE t ADD COLUMN c", true, "ALTER"},
		{"-- DROP TABLE x\nSELECT 1", false, ""},

		// 大小写：关键字比较必须忽略大小写
		{"insert or replace into t values (1)", true, "REPLACE"},
		{"Insert Or Replace Into t Values (1)", true, "REPLACE"},
		{"INSERT OR REPLACE INTO t VALUES (1)", true, "REPLACE"},
		{"INSERT INTO t VALUES (1)", false, ""},
		// REPLACE INTO 是 INSERT OR REPLACE 的别名，此前不被识别
		{"REPLACE INTO t VALUES (1)", true, "REPLACE"},
		{"replace into t values (1)", true, "REPLACE"},

		// WITH 开头的语句：CTE 只为主语句供数，危险的是 CTE 之后的主语句
		{"WITH x AS (SELECT 1) DELETE FROM users", true, "WHERE"},
		{"with x as (select 1) delete from users", true, "WHERE"},
		{"WITH x AS (SELECT 1) UPDATE users SET a = 1", true, "WHERE"},
		{"WITH x AS (SELECT 1) DELETE FROM users WHERE id = 1", true, "删除"},
		{"WITH x AS (SELECT 1) UPDATE users SET a = 1 WHERE id = 2", false, ""},
		{"WITH x AS (SELECT 1) INSERT OR REPLACE INTO t VALUES (1)", true, "REPLACE"},
		{"WITH x AS (SELECT 1) REPLACE INTO t VALUES (1)", true, "REPLACE"},
		// CTE 体内的 WHERE 不是主语句的顶层条件
		{"WITH x AS (SELECT * FROM t WHERE id = 1) DELETE FROM users", true, "WHERE"},
		// 多个 CTE / 递归 / 显式列名 / MATERIALIZED 变体
		{"WITH a AS (SELECT 1), b AS (SELECT 2) DELETE FROM users", true, "WHERE"},
		{"WITH RECURSIVE cnt(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM cnt LIMIT 10) DELETE FROM users", true, "WHERE"},
		{"WITH x AS NOT MATERIALIZED (SELECT 1) UPDATE users SET a = 1", true, "WHERE"},
		{"WITH x AS MATERIALIZED (SELECT 1) DELETE FROM users", true, "WHERE"},
		{"WITH x(a, b) AS (VALUES (1, 2)), y AS (SELECT 1 WHERE 1) DELETE FROM users", true, "WHERE"},
		{`WITH x AS (SELECT ')' AS c, (SELECT 1) AS d) DELETE FROM users`, true, "WHERE"},
		// 纯查询的 CTE 仍然安全；子查询里的 WITH 不是语句级 CTE
		{"WITH x AS (SELECT 1) SELECT * FROM x", false, ""},
		{"WITH x(a, b) AS (VALUES (1, 2)) SELECT * FROM x", false, ""},
		{"SELECT * FROM (WITH z AS (SELECT 1) SELECT * FROM z)", false, ""},
	}
	for _, c := range cases {
		rep := AnalyzeDangerous(c.in)
		if rep.Dangerous != c.danger {
			t.Errorf("AnalyzeDangerous(%q).Dangerous = %v, want %v (reason=%s)", c.in, rep.Dangerous, c.danger, rep.Reason)
			continue
		}
		if c.contains != "" && !strings.Contains(rep.Reason, c.contains) {
			t.Errorf("AnalyzeDangerous(%q) 原因 %q 应包含 %q", c.in, rep.Reason, c.contains)
		}
	}
}

// 写入语句（INSERT/UPDATE/DELETE/REPLACE，可带 WITH 前缀）带顶层 RETURNING 子句时，
// 既改数据又返回行：必须识别出来，按查询执行才能取回返回行。
func TestIsWriteReturning(t *testing.T) {
	yes := []string{
		"INSERT INTO t (a) VALUES (1) RETURNING id, a",
		"insert into t values (1) returning *",
		"UPDATE t SET a = 1 WHERE id = 2 RETURNING *",
		"DELETE FROM t WHERE id = 3 RETURNING id",
		"REPLACE INTO t VALUES (1) RETURNING *",
		"WITH c AS (SELECT 1) INSERT INTO t SELECT * FROM c RETURNING id",
		"INSERT INTO t (a) VALUES (1) -- 注释\nRETURNING id",
	}
	no := []string{
		"INSERT INTO t (a) VALUES (1)",
		"SELECT * FROM t",
		"INSERT INTO t (a) SELECT 'RETURNING'", // 字符串字面量里的关键字
		`INSERT INTO t ("returning") VALUES (1)`,
		"SELECT returning FROM t", // 普通查询里恰好叫 returning 的列
	}
	for _, sql := range yes {
		if !IsWriteReturning(sql) {
			t.Errorf("IsWriteReturning(%q) = false，期望 true", sql)
		}
	}
	for _, sql := range no {
		if IsWriteReturning(sql) {
			t.Errorf("IsWriteReturning(%q) = true，期望 false", sql)
		}
	}
}

func TestSplitStatements(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", []string{}},
		{";;;", []string{}},
		{"SELECT 1", []string{"SELECT 1"}},
		{"SELECT 1; SELECT 2;", []string{"SELECT 1", "SELECT 2"}},
		{"  INSERT INTO t VALUES ('a;b') ;  DELETE FROM t  ", []string{"INSERT INTO t VALUES ('a;b')", "DELETE FROM t"}},
		{"-- comment\nSELECT 1; /* ; */ SELECT 2", []string{"SELECT 1", "SELECT 2"}},
		{"SELECT 'it''s;ok'; SELECT 3", []string{"SELECT 'it''s;ok'", "SELECT 3"}},
		{"SELECT \"a;b\" FROM t", []string{`SELECT "a;b" FROM t`}},
		// 方括号标识符内的分号同样不是语句边界
		{"SELECT [a;b] FROM t", []string{"SELECT [a;b] FROM t"}},
	}
	for _, c := range cases {
		got := SplitStatements(c.in)
		if len(got) != len(c.want) {
			t.Errorf("SplitStatements(%q) = %v, want %v", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("SplitStatements(%q)[%d] = %q, want %q", c.in, i, got[i], c.want[i])
			}
		}
	}
}

func TestHasTopLevelWhere(t *testing.T) {
	yes := []string{
		"UPDATE t SET a=1 WHERE id=2",
		"update t set a=1 where id=2",
		"DELETE FROM t WHERE id IN (SELECT id FROM b WHERE x=1)",
		"UPDATE t SET a='x' WHERE id=1",
		`UPDATE t SET a="WHERE" WHERE id=1`,
	}
	no := []string{
		"UPDATE t SET a=1",
		"DELETE FROM t",
		"UPDATE t SET x=(SELECT 1 WHERE 1=1)",
		"UPDATE t SET note='the where clause'",
		"UPDATE t SET a=WHEREID", // WHEREID 是单个标识符，不算关键字
	}
	for _, s := range yes {
		if !hasTopLevelWhere(Normalize(s)) {
			t.Errorf("hasTopLevelWhere(%q) 应为 true", s)
		}
	}
	for _, s := range no {
		if hasTopLevelWhere(Normalize(s)) {
			t.Errorf("hasTopLevelWhere(%q) 应为 false", s)
		}
	}
}

func TestIsTransactionControl(t *testing.T) {
	yes := []string{"BEGIN", "begin transaction", "COMMIT", "rollback", "SAVEPOINT sp1", "RELEASE sp1", "END"}
	no := []string{"SELECT 1", "BEGINNING", "INSERT INTO t VALUES (1)", "CREATE TABLE t(a)"}
	for _, s := range yes {
		if !IsTransactionControl(s) {
			t.Errorf("IsTransactionControl(%q) 应为 true", s)
		}
	}
	for _, s := range no {
		if IsTransactionControl(s) {
			t.Errorf("IsTransactionControl(%q) 应为 false", s)
		}
	}
}

// 触发器体内的分号不是语句边界，CREATE TRIGGER 必须整体成一条语句：
// 否则单条执行被判成多语句、多语句执行被拆碎，SQL 页无法创建触发器。
const triggerWithBody = "CREATE TRIGGER trg AFTER INSERT ON t BEGIN " +
	"INSERT INTO log(msg) VALUES ('new'); UPDATE c SET n = n + 1; END"

// squashLines 把空白折叠为单个空格（stripComments 会把注释替换成一个空格）。
func squashSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func TestSplitStatementsTrigger(t *testing.T) {
	triggerCaseBody := "CREATE TRIGGER trg BEFORE UPDATE ON t FOR EACH ROW " +
		"WHEN (CASE WHEN new.a > 0 THEN 1 ELSE 0 END) = 1 BEGIN " +
		"UPDATE t SET b = CASE WHEN new.a = 1 THEN 'END' ELSE 'end' END, " +
		"c = CASE new.a WHEN 2 THEN 'x' ELSE 'y' END WHERE a = new.a; END"
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"单条触发器", triggerWithBody + ";", []string{triggerWithBody}},
		{"小写关键字", "create trigger trg after insert on t begin insert into log values (1); delete from log where id = 1; end",
			[]string{"create trigger trg after insert on t begin insert into log values (1); delete from log where id = 1; end"}},
		{"TEMP TRIGGER", "CREATE TEMP TRIGGER trg AFTER INSERT ON t BEGIN SELECT 1; END; SELECT 2",
			[]string{"CREATE TEMP TRIGGER trg AFTER INSERT ON t BEGIN SELECT 1; END", "SELECT 2"}},
		{"触发器前有语句", "CREATE TABLE t (a);\n" + triggerWithBody, []string{"CREATE TABLE t (a)", triggerWithBody}},
		{"触发器后有语句", triggerWithBody + ";\nINSERT INTO t VALUES (1); SELECT 1;",
			[]string{triggerWithBody, "INSERT INTO t VALUES (1)", "SELECT 1"}},
		{"两个触发器", triggerWithBody + "; " + strings.Replace(triggerWithBody, "trg", "trg2", 1),
			[]string{triggerWithBody, strings.Replace(triggerWithBody, "trg", "trg2", 1)}},
		{"WHEN 与体内含 CASE … END", triggerCaseBody, []string{triggerCaseBody}},
		{"体内字符串含 END 与分号", "CREATE TRIGGER trg AFTER INSERT ON t BEGIN UPDATE t SET note = 'the END; is here' WHERE 1; END",
			[]string{"CREATE TRIGGER trg AFTER INSERT ON t BEGIN UPDATE t SET note = 'the END; is here' WHERE 1; END"}},
		{"名称是带引号的关键字", `CREATE TRIGGER "end" AFTER INSERT ON t BEGIN SELECT 1; END; SELECT 2`,
			[]string{`CREATE TRIGGER "end" AFTER INSERT ON t BEGIN SELECT 1; END`, "SELECT 2"}},
		{"体内注释", "CREATE TRIGGER trg AFTER INSERT ON t BEGIN -- a; b\n SELECT 1; /* ; */ SELECT 2; END",
			[]string{"CREATE TRIGGER trg AFTER INSERT ON t BEGIN SELECT 1; SELECT 2; END"}},
	}
	for _, c := range cases {
		got := SplitStatements(c.in)
		if len(got) != len(c.want) {
			t.Errorf("%s: SplitStatements 得到 %d 条，期望 %d 条: %q", c.name, len(got), len(c.want), got)
			continue
		}
		for i := range got {
			if squashSpace(got[i]) != squashSpace(c.want[i]) {
				t.Errorf("%s: 第 %d 条 = %q，期望 %q", c.name, i+1, got[i], c.want[i])
			}
		}
	}
}

func TestTriggerStatementCountsAsSingle(t *testing.T) {
	if n := CountStatements(triggerWithBody); n != 1 {
		t.Errorf("CountStatements(触发器) = %d，期望 1", n)
	}
	if n := CountStatements(triggerWithBody + "; SELECT 1;"); n != 2 {
		t.Errorf("CountStatements(触发器 + 语句) = %d，期望 2", n)
	}
	got, err := ValidateSingle(triggerWithBody + ";")
	if err != nil {
		t.Errorf("ValidateSingle(触发器) 不应报错: %v", err)
	} else if squashSpace(got) != triggerWithBody {
		t.Errorf("ValidateSingle(触发器) = %q", got)
	}
	if Classify(triggerWithBody) != KindExec {
		t.Errorf("触发器 DDL 应归为写入类语句")
	}
	if IsTransactionControl(triggerWithBody) {
		t.Errorf("触发器 DDL 不应被判为事务控制")
	}
}
