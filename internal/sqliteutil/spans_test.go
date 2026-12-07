package sqliteutil

import (
	"strings"
	"testing"
)

// 回归（体验优化 1）：SQL 页要能"执行光标所在的语句"，需要每条语句在原文中的位置。
// 偏移是 UTF-16 code unit（与 JS 字符串下标一致）；Start 是语句的第一个有效字符
// （跳过空白与注释），End 在结束分号之后，最后一条没有分号时是文本末尾。
func TestStatementSpans(t *testing.T) {
	const trig = "CREATE TRIGGER t AFTER INSERT ON x BEGIN INSERT INTO logs VALUES(1); UPDATE y SET a = 1; END;"
	cases := []struct {
		name string
		in   string
		want []Span
	}{
		{"空输入", "", nil},
		{"只有空白与注释", "  -- nothing\n/* still nothing */", nil},
		{"单条带分号", "SELECT 1;", []Span{{0, 9}}},
		{"两条", "SELECT 1;\nSELECT 2;", []Span{{0, 9}, {10, 19}}},
		{"最后一条没有分号", "SELECT 1;\nSELECT 2", []Span{{0, 9}, {10, 18}}},
		{"前导注释属于后面那条", "-- all users\nSELECT * FROM users;", []Span{{13, 33}}},
		{"注释里的分号不算边界", "SELECT ';'; -- a;b\nSELECT 2;", []Span{{0, 11}, {19, 28}}},
		{"注释与孤立分号之间没有语句", "SELECT 1; /* note */;\nSELECT 2;", []Span{{0, 9}, {22, 31}}},
		{"偏移按 UTF-16 计（中文 1、表情 2）", "SELECT '中';\n-- 😀\nSELECT 2;", []Span{{0, 11}, {18, 27}}},
		{"触发器体内的分号不断句", trig + "\nSELECT 1;", []Span{{0, len(trig)}, {len(trig) + 1, len(trig) + 10}}},
		{"引号标识符里的分号", `SELECT "a;b" FROM t;`, []Span{{0, 20}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := StatementSpans(c.in)
			if len(got) != len(c.want) {
				t.Fatalf("StatementSpans(%q) = %v, want %v", c.in, got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("StatementSpans(%q)[%d] = %v, want %v", c.in, i, got[i], c.want[i])
				}
				text := strings.TrimSpace(strings.TrimSuffix(c.in[got[i].Start:got[i].End], ";"))
				if text == "" {
					t.Errorf("区间 %d 切出来是空的", i)
				}
			}
			// 区间数必须与拆分器给出的语句数一致：两者共用同一套边界规则
			if n := len(SplitStatements(c.in)); n != len(got) {
				t.Errorf("StatementSpans 给出 %d 条，SplitStatements 给出 %d 条", len(got), n)
			}
		})
	}
}

// SplitStatements 改为由原文区间扫描派生：输出必须保持原有契约
// （去注释、去首尾空白与结尾分号、空语句不出现）。
func TestSplitStatementsDerivedFromSpans(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"  ;;  ", ""},
		{"SELECT 1 /* c */ -- d\n;", "SELECT 1"},
		{"-- a\n/* b */ SELECT 1; /* c */ ; SELECT 2 ;", "SELECT 1|SELECT 2"},
		{"SELECT 1;;;SELECT 2", "SELECT 1|SELECT 2"},
		{"/* c */;", ""},
	}
	for _, c := range cases {
		if got := strings.Join(SplitStatements(c.in), "|"); got != c.want {
			t.Errorf("SplitStatements(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
