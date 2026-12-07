package sqliteutil

import "strings"

// maskMinDigits 整数字面量达到这个位数就遮蔽：手机号、证件号、卡号一类的值都在七位以上，
// 而 LIMIT、偏移、年份、小金额远达不到。八位的日期会跟着被遮，取舍是宁多遮不漏。
// 带小数点的是测量值而不是编号，不在此列。
const maskMinDigits = 7

// MaskLiterals 把 SQL 里的字面量替换成占位符，用于日志：失败的语句原文可能带着口令、
// 令牌、手机号之类的值，而排查问题用不到具体内容。
//   - 字符串与 BLOB 字面量（'…'、x'…'）→ '?'、x'?'
//   - 位数较多的整数（≥ 7 位）→ ?
//   - 引号标识符（"…"、[…]、`…`）与参数占位符（?、:n、@n、$n）原样保留
//   - 注释去掉
func MaskLiterals(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	i, n := 0, len(sql)
	for i < n {
		c := sql[i]
		switch {
		case c == '\'':
			b.WriteString("'?'")
			i = skipQuoted(sql, i)
		case c == '"' || c == '`' || c == '[':
			j := skipQuoted(sql, i)
			b.WriteString(sql[i:j])
			i = j
		case (c == 'x' || c == 'X') && i+1 < n && sql[i+1] == '\'' && (i == 0 || !maskIdentByte(sql[i-1])):
			b.WriteString("x'?'")
			i = skipQuoted(sql, i+1)
		case c == '-' && i+1 < n && sql[i+1] == '-':
			for i < n && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
		case c == '/' && i+1 < n && sql[i+1] == '*':
			if j := strings.Index(sql[i+2:], "*/"); j >= 0 {
				i += j + 4
			} else {
				i = n
			}
			b.WriteByte(' ')
		case c >= '0' && c <= '9' && (i == 0 || !maskNumberContinuation(sql[i-1])):
			// 数字字面量：整数部分 + 可选的小数部分（指数部分由主循环按普通字符保留）
			j := i
			for j < n && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			if j < n && sql[j] == '.' {
				// 小数：原样保留，连同小数部分一起抄过去
				for j < n && sql[j] >= '0' && sql[j] <= '9' {
					j++
				}
				b.WriteString(sql[i:j])
			} else if j-i >= maskMinDigits {
				b.WriteByte('?')
			} else {
				b.WriteString(sql[i:j])
			}
			i = j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// maskIdentByte 判断字节是否可能出现在裸标识符里。
func maskIdentByte(c byte) bool {
	return c == '_' || c == '$' ||
		(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

// maskNumberContinuation 判断前一个字节是否说明当前位置的数字属于标识符或
// 参数占位符的一部分（col1、$1、?5、:2、@1），而不是数字字面量的开头。
func maskNumberContinuation(prev byte) bool {
	return maskIdentByte(prev) || prev == '.' || prev == ':' || prev == '@' || prev == '#'
}
