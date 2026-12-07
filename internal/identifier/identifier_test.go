package identifier

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"users", `"users"`},
		{`a"b`, `"a""b"`},
		{"中文表", `"中文表"`},
		{"order", `"order"`},
	}
	for _, c := range cases {
		if got := Quote(c.in); got != c.want {
			t.Errorf("Quote(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestValidate(t *testing.T) {
	ok := []string{"users", "order", "user_1", "中文表", "tbl-name", "a b", "t.x", "col$"}
	for _, name := range ok {
		if err := Validate(name); err != nil {
			t.Errorf("Validate(%q) 不应报错: %v", name, err)
		}
	}

	bad := []string{"", "   ", `a"b`, "a;b", "x'y", "a\nb", "col(", "col)", "a\tb"}
	for _, name := range bad {
		if err := Validate(name); !errors.Is(err, ErrInvalidCharacter) && !errors.Is(err, ErrEmpty) {
			t.Errorf("Validate(%q) 应报错，实际: %v", name, err)
		}
	}
}

func TestValidateAndQuote(t *testing.T) {
	quoted, err := ValidateAndQuote("users")
	if err != nil || quoted != `"users"` {
		t.Fatalf("ValidateAndQuote(users) = %q, %v", quoted, err)
	}
	if _, err := ValidateAndQuote(`u"m`); err == nil {
		t.Fatal("含双引号的标识符应被拒绝")
	}
}

// 引用已有对象只要求能安全引用：SQL 页/外部工具建出的列名可以是任意字符，
// 字符白名单会把它们挡在排序/筛选/编辑之外（P2-14）。
func TestQuoteExisting(t *testing.T) {
	cases := []struct{ in, want string }{
		{"count+1", `"count+1"`},
		{"金额（元）", `"金额（元）"`},
		{"a[0]", `"a[0]"`},
		{`x"y`, `"x""y"`},
		{"a;b", `"a;b"`},
		{"select ", `"select "`},
		{"it's", `"it's"`},
	}
	for _, c := range cases {
		got, err := QuoteExisting(c.in)
		if err != nil || got != c.want {
			t.Errorf("QuoteExisting(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	for _, name := range []string{"", "   ", "a\x00b", "a\nb", "a\tb", "a\rb", "a\u0085b", "a\u009fb"} {
		if _, err := QuoteExisting(name); err == nil {
			t.Errorf("QuoteExisting(%q) 应被拒绝", name)
		}
	}
	// 新建名字仍走字符白名单
	for _, name := range []string{"count+1", "a;b", `x"y`, "金额（元）"} {
		if _, err := ValidateAndQuote(name); err == nil {
			t.Errorf("ValidateAndQuote(%q) 应被拒绝（新建名字保持白名单）", name)
		}
	}
}

func TestSanitize(t *testing.T) {
	if got, want := Sanitize(`ord"er;--（2024）[x]`), `ord_er_--_2024__x_`; got != want {
		t.Errorf("Sanitize = %q, want %q", got, want)
	}
	// 结果必须能作为新建名字通过白名单，且不会切出半个多字节字符
	long := strings.Repeat("中文列名", 40) + `+"`
	got := Sanitize(long)
	if err := Validate(got); err != nil {
		t.Errorf("Sanitize 结果应通过 Validate: %q %v", got, err)
	}
	if len(got) > MaxIdent || !utf8.ValidString(got) {
		t.Errorf("Sanitize 结果应不超过 %d 字节且为合法 UTF-8: len=%d", MaxIdent, len(got))
	}
	if got := Sanitize("+++"); got != "___" {
		t.Errorf("Sanitize(+++) = %q", got)
	}

	clip := []struct {
		in   string
		max  int
		want string
	}{
		{"中文字", 4, "中"},
		{"ab中", 2, "ab"},
		{"abc", 5, "abc"},
		{"", 3, ""},
	}
	for _, c := range clip {
		if got := Clip(c.in, c.max); got != c.want {
			t.Errorf("Clip(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

// Suggest 用于把 CSV 表头改写成新表列名：连续的被替换字符折成一个 _，只去掉因替换产生的首尾 _。
func TestSuggest(t *testing.T) {
	cases := map[string]string{
		"金额(元)":   "金额_元",
		"_id":     "_id",
		"a/b":     "a_b",
		"count+1": "count_1",
		"a//b":    "a_b",
		"(a)":     "a",
		"中 文":     "中 文",
		"订单 ID":   "订单 ID",
		",,,":     "",
		"001":     "001",
	}
	for in, want := range cases {
		if got := Suggest(in); got != want {
			t.Errorf("Suggest(%q) = %q, want %q", in, got, want)
		}
	}
	// 非空结果必须能直接当新建名字用
	for in, got := range cases {
		if got == "" {
			continue
		}
		if _, err := ValidateAndQuote(got); err != nil {
			t.Errorf("Suggest(%q) = %q 未通过校验: %v", in, got, err)
		}
	}
	// 结果必须能作为新建名字通过白名单，且不会切出半个多字节字符
	long := strings.Repeat("中文列名", 40) + `+"`
	if got := Suggest(long); len(got) > MaxIdent || !utf8.ValidString(got) {
		t.Errorf("Suggest 结果应不超过 %d 字节且为合法 UTF-8: len=%d", MaxIdent, len(got))
	}
	if err := Validate(Suggest(long)); err != nil {
		t.Errorf("Suggest 结果应通过 Validate: %q %v", Suggest(long), err)
	}
}
