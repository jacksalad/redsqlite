package sqliteutil

import "testing"

// 加固点实证：失败的 SQL 原文会截前 200 个字符写进日志，INSERT/UPDATE 里的口令、令牌、
// 手机号原样落盘。排查问题只需要语句结构，不需要具体值。
func TestMaskLiterals(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"字符串字面量", "SELECT * FROM users WHERE name = 'bob' AND pwd = 'hunter2'",
			"SELECT * FROM users WHERE name = '?' AND pwd = '?'"},
		{"转义引号与 BLOB", "INSERT INTO t (a, b) VALUES ('it''s', x'00FF')",
			"INSERT INTO t (a, b) VALUES ('?', x'?')"},
		{"大写 X 的 BLOB", "INSERT INTO t VALUES (X'deadbeef')", "INSERT INTO t VALUES (x'?')"},
		{"引号标识符保留", `SELECT "name", [col], ` + "`x`" + ` FROM t`,
			`SELECT "name", [col], ` + "`x`" + ` FROM t`},
		{"标识符里的转义引号保留", `SELECT "it""s" FROM t`, `SELECT "it""s" FROM t`},
		{"长数字遮蔽", "UPDATE users SET phone = 13800000000 WHERE id = 1234567890123456",
			"UPDATE users SET phone = ? WHERE id = ?"},
		{"短数字保留", "SELECT * FROM t WHERE y = 2026 AND a = 123456 AND z = 1.5 LIMIT 1000 OFFSET 20",
			"SELECT * FROM t WHERE y = 2026 AND a = 123456 AND z = 1.5 LIMIT 1000 OFFSET 20"},
		{"七位起步（八位日期宁可多遮）", "SELECT * FROM t WHERE d = 20261207 AND e = 1234567",
			"SELECT * FROM t WHERE d = ? AND e = ?"},
		{"十六进制与指数形式不是长数字", "SELECT 0x1F, 1e20, 1.0000001", "SELECT 0x1F, 1e20, 1.0000001"},
		{"参数占位符保留", "INSERT INTO t VALUES (?, :name, @v, $1, ?5)", "INSERT INTO t VALUES (?, :name, @v, $1, ?5)"},
		{"名字以数字结尾不是字面量", "SELECT col1, v2_3 FROM t", "SELECT col1, v2_3 FROM t"},
		{"未闭合的字符串照样遮蔽", "INSERT INTO t VALUES ('abc", "INSERT INTO t VALUES ('?'"},
		{"未闭合的标识符保留", `SELECT "abc`, `SELECT "abc`},
		{"注释去掉", "UPDATE t SET a = 1 -- password: hunter2\n, b = 2 /* token */",
			"UPDATE t SET a = 1  \n, b = 2  "},
		{"空串与仅空白", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := MaskLiterals(c.in); got != c.want {
				t.Errorf("MaskLiterals(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
