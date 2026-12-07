package tabular

import (
	"reflect"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/internal/identifier"
)

// 体验优化 3："导入到新表"按内容推断列类型。前导零与超长数字串必须留在文本里。
func TestInferTypes(t *testing.T) {
	cases := []struct {
		name string
		rows [][]string
		want []string
	}{
		{"整数 / 小数 / 文本", [][]string{{"1", "1.5", "a"}, {"2", "2", "b"}, {"-3", "1e3", ""}},
			[]string{TypeInteger, TypeReal, TypeText}},
		{"整数里混进小数按 REAL", [][]string{{"1"}, {"2.5"}}, []string{TypeReal}},
		{"数字里混进文本按 TEXT", [][]string{{"1"}, {"x"}, {"3"}}, []string{TypeText}},
		{"前导零按文本", [][]string{{"007"}, {"8"}}, []string{TypeText}},
		{"单个 0 是整数", [][]string{{"0"}, {"+5"}}, []string{TypeInteger}},
		{"超长数字串按文本", [][]string{{"123456789012345678"}}, []string{TypeInteger}},
		{"超长数字串按文本（19 位）", [][]string{{"1234567890123456789"}}, []string{TypeText}},
		{"全空的列按文本", [][]string{{"", ""}, {"", ""}}, []string{TypeText, TypeText}},
		{"行短时缺的单元格按空", [][]string{{"1"}}, []string{TypeInteger, TypeText}},
		{"没有数据行", nil, []string{TypeText, TypeText, TypeText}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			width := len(c.want)
			if got := InferTypes(c.rows, width); !reflect.DeepEqual(got, c.want) {
				t.Errorf("InferTypes = %v, want %v", got, c.want)
			}
		})
	}
	if got := InferTypes([][]string{{" 42 ", "\t3.5\n"}}, 2); !reflect.DeepEqual(got, []string{TypeInteger, TypeReal}) {
		t.Errorf("首尾空白不应影响推断: %v", got)
	}
	if types := InferTypes(nil, 2); strings.Join(types, ",") != "TEXT,TEXT" {
		t.Errorf("空输入也应返回 width 个类型: %v", types)
	}
}

// 新表列名由表头改写而来：必须是合法的新建名字，且非空、唯一。
func TestInferColumns(t *testing.T) {
	headers := []string{"订单 ID", "金额(元)", "id", "id", "a/b", "count+1", "", "单价/元"}
	types := []string{"1", "1.5", "x", "y", "z", "w", "v", "u"}
	got := InferColumns(headers, [][]string{types})
	want := []ColumnDef{
		{Name: "订单 ID", Type: TypeInteger}, {Name: "金额_元", Type: TypeReal}, {Name: "id", Type: TypeText},
		{Name: "id_2", Type: TypeText}, {Name: "a_b", Type: TypeText}, {Name: "count_1", Type: TypeText},
		{Name: "c7", Type: TypeText}, {Name: "单价_元", Type: TypeText},
	}
	if len(got) != len(want) {
		t.Fatalf("应与表头一一对应: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 列应为 %+v，得到 %+v", i+1, want[i], got[i])
		}
	}
	// 每个建议名都必须能直接通过新建名字的校验
	for _, c := range got {
		if err := identifier.Validate(c.Name); err != nil {
			t.Errorf("建议名 %q 未通过校验: %v", c.Name, err)
		}
	}
}
