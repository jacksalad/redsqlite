package csvimport

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/internal/tabular"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// 体验优化 3：中文 Windows 的 Excel 导出的 CSV 默认是 GBK，以前会静默导入成乱码；
// 分隔符也可以手动覆盖。

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
	return path
}

func encodeGBK(t *testing.T, s string) []byte {
	t.Helper()
	out, _, err := transform.String(simplifiedchinese.GBK.NewEncoder(), s)
	if err != nil {
		t.Fatalf("GBK 编码失败: %v", err)
	}
	return []byte(out)
}

func encodeUTF16LE(t *testing.T, s string) []byte {
	t.Helper()
	out, _, err := transform.Bytes(unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder(), []byte(s))
	if err != nil {
		t.Fatalf("UTF-16 编码失败: %v", err)
	}
	return append([]byte{0xFF, 0xFE}, out...)
}

func TestParseDetectsEncoding(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"UTF-8 带 BOM", append([]byte{0xEF, 0xBB, 0xBF}, []byte("a,b\n1,2\n")...), EncodingUTF8},
		{"纯 ASCII 就是 UTF-8", []byte("a,b\n1,2\n"), EncodingUTF8},
		{"GBK", encodeGBK(t, "姓名,城市\n张三,北京\n李四,上海\n"), EncodingGBK},
		{"UTF-16LE 带 BOM", encodeUTF16LE(t, "a,b\r\n1,中文\r\n"), "utf-16le"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeFile(t, "t.csv", c.data)
			p, err := Parse(path, true, Options{})
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if p.Encoding != c.want {
				t.Errorf("编码应识别为 %q，得到 %q", c.want, p.Encoding)
			}
			// 行数因用例而异（GBK 用例有两行），只断言列数与首行
			if len(p.Columns) != 2 || len(p.Rows) < 1 || len(p.Rows[0]) != 2 {
				t.Fatalf("应解析出 2 列且至少 1 行: %+v", p)
			}
		})
	}

	t.Run("GBK 内容解码正确", func(t *testing.T) {
		path := writeFile(t, "gbk.csv", encodeGBK(t, "姓名,城市\n张三,北京\n"))
		p, err := Parse(path, true, Options{})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !reflect.DeepEqual(p.Columns, []string{"姓名", "城市"}) || !reflect.DeepEqual(p.Rows[0], []string{"张三", "北京"}) {
			t.Errorf("GBK 解码不对: %q %q", p.Columns, p.Rows[0])
		}
	})

	t.Run("UTF-16 内容解码正确", func(t *testing.T) {
		path := writeFile(t, "u16.csv", encodeUTF16LE(t, "a,b\r\n1,中文\r\n"))
		p, err := Parse(path, true, Options{})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if p.Rows[0][1] != "中文" {
			t.Errorf("UTF-16 解码不对: %q", p.Rows[0])
		}
	})
}

func TestParseEncodingOverride(t *testing.T) {
	path := writeFile(t, "gbk.csv", encodeGBK(t, "姓名,城市\n张三,北京\n"))

	// 显式指定 gbk：结果与自动识别一致
	p, err := Parse(path, true, Options{Encoding: EncodingGBK})
	if err != nil || p.Encoding != EncodingGBK || p.Rows[0][0] != "张三" {
		t.Errorf("指定 gbk 应正确解码: %+v, %v", p, err)
	}

	// 不支持的编码：明确报错，而不是悄悄按别的编码读
	if _, err := Parse(path, true, Options{Encoding: "latin1"}); err == nil {
		t.Errorf("不支持的编码应报错")
	}

	// 没有 BOM 的 UTF-16 指定 utf-16：按小端处理
	raw, _, err := transform.Bytes(unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder(), []byte("a,b\n1,x\n"))
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	p, err = Parse(writeFile(t, "u16nobom.csv", raw), true, Options{Encoding: EncodingUTF16})
	if err != nil || p.Encoding != "utf-16le" || len(p.Columns) != 2 {
		t.Errorf("指定 utf-16 应按小端解码: %+v, %v", p, err)
	}
}

func TestParseDelimiterOverride(t *testing.T) {
	// 竖线不在自动识别的候选里：不指定时整行是一列，指定后是三列
	path := writeFile(t, "pipe.csv", []byte("a|b|c\n1|2|3\n"))

	auto, err := Parse(path, true, Options{})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(auto.Columns) != 1 {
		t.Errorf("自动识别不出竖线时应得到 1 列，得到 %d", len(auto.Columns))
	}

	piped, err := Parse(path, true, Options{Delim: "|"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !reflect.DeepEqual(piped.Columns, []string{"a", "b", "c"}) || !reflect.DeepEqual(piped.Rows[0], []string{"1", "2", "3"}) {
		t.Errorf("指定竖线后应解析出 3 列: %q %q", piped.Columns, piped.Rows[0])
	}
	if piped.Delim != "|" {
		t.Errorf("应报告实际使用的分隔符，得到 %q", piped.Delim)
	}

	tabbed, err := Parse(writeFile(t, "tab.csv", []byte("a\tb\n1\t2\n")), true, Options{Delim: "\t"})
	if err != nil || len(tabbed.Columns) != 2 || tabbed.Delim != "\t" {
		t.Errorf("指定制表符应解析出 2 列: %+v, %v", tabbed, err)
	}

	for _, bad := range []string{"ab", "\"", "\n"} {
		if _, err := Parse(path, true, Options{Delim: bad}); err == nil {
			t.Errorf("分隔符 %q 应报错", bad)
		}
	}
}

// 类型推断不能只看预览的前 50 行：第 51 行才出现文本的列不能判成数字。
func TestParseInfersTypesBeyondPreview(t *testing.T) {
	var b strings.Builder
	b.WriteString("id,note\n")
	for i := 0; i < tabular.PreviewRows; i++ {
		b.WriteString("1,100\n")
	}
	b.WriteString("2,稍后备注\n")
	path := writeFile(t, "late.csv", []byte(b.String()))

	p, err := Parse(path, true, Options{})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(p.Rows) != tabular.PreviewRows || !p.Truncated {
		t.Fatalf("预览应只有 %d 行并标记截断: %d, %v", tabular.PreviewRows, len(p.Rows), p.Truncated)
	}
	if len(p.Inferred) != 2 || p.Inferred[0].Type != tabular.TypeInteger || p.Inferred[1].Type != tabular.TypeText {
		t.Errorf("列类型应为 INTEGER / TEXT，得到 %+v", p.Inferred)
	}
}

// 导入与预览必须用同一套选项：GBK 文件指定编码后导入的数据才是对的。
func TestImportHonorsEncoding(t *testing.T) {
	path := writeFile(t, "gbk.csv", encodeGBK(t, "name\n张三\n李四\n"))
	db := openDB(t)
	if _, err := db.Exec(`CREATE TABLE g (name TEXT)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	res, err := Import(context.Background(), db, tabular.ImportRequest{
		Path: path, Table: "g", HasHeader: true, Mapping: []string{"name"}, Encoding: EncodingGBK,
	}, nil)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if res.Inserted != 2 {
		t.Errorf("应导入 2 行，得到 %d", res.Inserted)
	}
	var name string
	if err := db.QueryRow(`SELECT name FROM g ORDER BY rowid LIMIT 1`).Scan(&name); err != nil || name != "张三" {
		t.Errorf("指定编码导入后数据不对: %q, %v", name, err)
	}
}
