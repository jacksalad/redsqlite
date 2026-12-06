package repository

import (
	"strings"
	"testing"

	"github.com/redjack/redsqlite/internal/identifier"
)

// 传输改表名时索引/触发器的 ON 子句改写（P2-20）：触发器的 ON <表> 后面没有括号，
// 旧规则按索引形态（表名后紧跟左括号）匹配，连带触发器的改表名传输必然失败。
// 新规则按词法扫描，只认事件关键字之后（索引为头部）第一个顶层 ON。
func TestRewriteOnTarget(t *testing.T) {
	const trg = "CREATE TRIGGER trg "
	const body = " BEGIN INSERT INTO logs(msg) VALUES ('x') ON CONFLICT(msg) DO UPDATE SET n = 1; END"
	cases := []struct {
		name, ddl, source, target, want string
	}{
		{"AFTER INSERT", trg + "AFTER INSERT ON users" + body, "users", `"members"`,
			trg + `AFTER INSERT ON "members"` + body},
		{"BEFORE UPDATE OF 带引号列名", trg + ` BEFORE UPDATE OF "on", [x] ON users FOR EACH ROW WHEN NEW.a > 1` + body, "users", `"members"`,
			trg + ` BEFORE UPDATE OF "on", [x] ON "members" FOR EACH ROW WHEN NEW.a > 1` + body},
		{"INSTEAD OF 触发器", strings.Replace(trg, "trg ", `trg"名" `, 1) + "INSTEAD OF DELETE ON users" + body, "users", `"members"`,
			strings.Replace(trg, "trg ", `trg"名" `, 1) + `INSTEAD OF DELETE ON "members"` + body},
		{"WHEN 子句里的 JOIN ON 不受影响", trg + "AFTER INSERT ON users WHEN EXISTS (SELECT 1 FROM a JOIN b ON a.id = b.id)" + body, "users", `"members"`,
			trg + `AFTER INSERT ON "members" WHEN EXISTS (SELECT 1 FROM a JOIN b ON a.id = b.id)` + body},
		{"小写与注释", "create trigger trg /* on x */ after insert -- c\n on users begin select 1; end", "users", `"members"`,
			"create trigger trg /* on x */ after insert -- c\n on \"members\" begin select 1; end"},
		{"带 schema 前缀只替换表名", trg + "AFTER INSERT ON main.users" + body, "users", `"members"`,
			trg + `AFTER INSERT ON main."members"` + body},
		{"表名大小写不敏感", trg + "AFTER INSERT ON Users" + body, "users", `"members"`,
			trg + `AFTER INSERT ON "members"` + body},
		{"三种引号表名", trg + "AFTER INSERT ON [users]" + body, "users", `"members"`,
			trg + `AFTER INSERT ON "members"` + body},
		{"双引号转义的源表名", trg + `AFTER INSERT ON "us""ers"` + body, `us"ers`, `"members"`,
			trg + `AFTER INSERT ON "members"` + body},
		{"中文裸表名与含 $ 的目标名", trg + "AFTER INSERT ON 用户" + body, "用户", `"a$x"`,
			trg + `AFTER INSERT ON "a$x"` + body},
		{"索引", "CREATE INDEX idx ON users (name)", "users", `"members"`, `CREATE INDEX idx ON "members" (name)`},
		{"唯一索引 IF NOT EXISTS", "CREATE UNIQUE INDEX IF NOT EXISTS idx ON users(name) DESC", "users", `"members"`,
			`CREATE UNIQUE INDEX IF NOT EXISTS idx ON "members"(name) DESC`},
		{"部分索引 WHERE 里的 ON 不受影响", `CREATE INDEX idx ON users (name) WHERE "on" > 'x ON y'`, "users", `"members"`,
			`CREATE INDEX idx ON "members" (name) WHERE "on" > 'x ON y'`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := rewriteOnTarget(c.ddl, c.source, c.target)
			if !ok || got != c.want {
				t.Fatalf("rewriteOnTarget = %q, %v; want %q", got, ok, c.want)
			}
		})
	}

	// 定位不到目标表、或表名与源表不符：必须失败而不是原样放行（否则触发器/索引
	// 会建到目标库里不相干的表上）
	for _, c := range []struct{ ddl, source string }{
		{trg + "AFTER INSERT ON other" + body, "users"},         // 表名不符
		{"CREATE VIEW v AS SELECT 1", "users"},                  // 既不是索引也不是触发器
		{trg + `AFTER INSERT ON "unterminated` + body, "users"}, // 引号未闭合
		{trg + "AFTER users" + body, "users"},                   // 没有事件关键字
		{"CREATE INDEX idx ON users", ""},                       // 源表名为空
	} {
		if got, ok := rewriteOnTarget(c.ddl, c.source, `"members"`); ok {
			t.Errorf("%q 不应改写成功，实际 %q", c.ddl, got)
		}
	}
}

// 建表语句的表名改写：四种引用形式都要认，裸表名允许非 ASCII 字符（中文表名不加引号
// 也合法，旧规则只认 ASCII 裸名，会报"无法解析源表的建表语句"）。
func TestRewriteCreateTableName(t *testing.T) {
	cases := []struct{ ddl, want string }{
		{"CREATE TABLE users (id INTEGER)", `CREATE TABLE "members" (id INTEGER)`},
		{`CREATE TABLE "users" (id INTEGER)`, `CREATE TABLE "members" (id INTEGER)`},
		{"CREATE TABLE [users] (id INTEGER)", `CREATE TABLE "members" (id INTEGER)`},
		{"CREATE TABLE `users` (id INTEGER)", "CREATE TABLE \"members\" (id INTEGER)"},
		{"CREATE TABLE 订单明细 (id INTEGER)", `CREATE TABLE "members" (id INTEGER)`},
		{"   CREATE TABLE IF NOT EXISTS users (id INTEGER)", `CREATE TABLE IF NOT EXISTS "members" (id INTEGER)`},
	}
	for _, c := range cases {
		got, err := rewriteCreateTableName(c.ddl, "members")
		if err != nil || got != c.want {
			t.Errorf("rewriteCreateTableName(%q) = %q, %v; want %q", c.ddl, got, err, c.want)
		}
	}
	// 含 $ 的目标表名必须原样写入（按正则替换时 $ 会被当成变量展开）
	quoted, err := identifier.ValidateAndQuote("a$x")
	if err != nil || quoted != `"a$x"` {
		t.Fatalf(`ValidateAndQuote("a$x") = %q, %v`, quoted, err)
	}
	if got, err := rewriteCreateTableName("CREATE TABLE users (id INTEGER)", "a$x"); err != nil || got != `CREATE TABLE "a$x" (id INTEGER)` {
		t.Errorf("含 $ 的目标表名改写错误: %q %v", got, err)
	}
	// 目标表名是新建的名字，仍走白名单
	if _, err := rewriteCreateTableName("CREATE TABLE users (id INTEGER)", "bad;name"); err == nil {
		t.Errorf("含白名单以外字符的目标表名应被拒绝")
	}
}
