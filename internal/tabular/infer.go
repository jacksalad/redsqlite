package tabular

import (
	"regexp"
	"strings"

	"github.com/redjack/redsqlite/internal/identifier"
)

// 推断出的列类型（与 SQLite 的类型亲和名一致）。
const (
	TypeText    = "TEXT"
	TypeInteger = "INTEGER"
	TypeReal    = "REAL"
)

var (
	integerRe = regexp.MustCompile(`^[+-]?\d+$`)
	numericRe = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)
)

// maxIntegerDigits 按整数处理的最多位数（int64 最多 19 位，留余量避免临界值出错）。
const maxIntegerDigits = 18

// InferRows 推断列类型时最多考察的数据行数：预览只有 50 行，而前几十行恰好全是数字的
// 文本列并不少见（序号列后面跟备注），多看一些行再下结论。
const InferRows = 500

// InferTypes 按数据内容推断各列的类型（"导入到新表"用；SQLite 的类型亲和很宽松，
// 推断只求给个合理的起点，用户可以在向导里改）：
//   - 全是整数 → INTEGER；
//   - 全是数字（整数或小数/指数）→ REAL；
//   - 其余（含全空的列）→ TEXT。
//
// 前导零（007、00123）与超长数字串（证件号、条码）按文本处理：存成整数会丢掉前导零或精度。
// rows 是数据行（不含表头），width 是列数；行短于 width 时缺的单元格按空处理。
func InferTypes(rows [][]string, width int) []string {
	types := make([]string, width)
	seen := make([]bool, width)
	for i := range types {
		types[i] = TypeInteger
	}
	for _, row := range rows {
		for i := 0; i < width && i < len(row); i++ {
			v := strings.TrimSpace(row[i])
			if v == "" {
				continue
			}
			seen[i] = true
			switch types[i] {
			case TypeInteger:
				if isIntegerLike(v) {
					continue
				}
				if integerRe.MatchString(v) {
					// 整数形式但不能安全存成整数（前导零、位数超限）：REAL 同样会丢前导零，只能按文本
					types[i] = TypeText
				} else if numericRe.MatchString(v) {
					types[i] = TypeReal
				} else {
					types[i] = TypeText
				}
			case TypeReal:
				if !numericRe.MatchString(v) {
					types[i] = TypeText
				}
			}
		}
	}
	for i := range types {
		if !seen[i] {
			types[i] = TypeText
		}
	}
	return types
}

// InferColumns 为"导入到新表"给出各列的建议定义，与 headers 一一对应：
// 列名是表头改写成合法的新建名字（见 identifier.Suggest）并保证非空、唯一，类型见 InferTypes。
func InferColumns(headers []string, rows [][]string) []ColumnDef {
	types := InferTypes(rows, len(headers))
	names := make([]string, len(headers))
	for i, h := range headers {
		names[i] = identifier.Suggest(h)
	}
	names = DedupeColumns(names)
	out := make([]ColumnDef, len(headers))
	for i := range out {
		out[i] = ColumnDef{Name: names[i], Type: types[i]}
	}
	return out
}

// isIntegerLike 判断是否适合存成 INTEGER：整数、没有前导零（单个 0 除外）、位数不超限。
func isIntegerLike(v string) bool {
	if !integerRe.MatchString(v) {
		return false
	}
	digits := strings.TrimLeft(v, "+-")
	return (len(digits) == 1 || digits[0] != '0') && len(digits) <= maxIntegerDigits
}
