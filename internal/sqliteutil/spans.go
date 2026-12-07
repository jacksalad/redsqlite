package sqliteutil

import (
	"strings"
	"unicode/utf16"
)

// Span 语句在 SQL 原文中的位置。偏移是 UTF-16 code unit 下标（与 JS 字符串下标一致）：
// Start 是语句的第一个有效字符（跳过空白与注释），End 在结束分号之后，
// 最后一条没有分号时是文本末尾。
type Span struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// span 字节下标的语句区间：start 是第一个有效字符，end 在结束分号之后。
type span struct{ start, end int }

// scanSpans 在原文上划定语句区间，是语句边界的唯一来源（SplitStatements 与
// StatementSpans 都由它派生）：
//   - 字符串、引号标识符与注释里的分号不是边界；
//   - 触发器（CREATE [TEMP|TEMPORARY] TRIGGER … BEGIN … END）体内也有分号，
//     只有与 BEGIN 配对的顶层 END 之后的分号才结束语句；体内 CASE … END 的
//     END 不闭合触发器体（按 CASE 深度抵消），引号内的关键字不参与计数；
//   - 相邻分号之间只有空白与注释时不产出区间。
func scanSpans(sql string) []span {
	var out []span
	started := false   // 当前语句已出现有效内容
	start := 0         // 当前语句第一个有效字符
	trigger := false   // 当前语句是触发器：体内的分号不断句
	bodyEnded := false // 触发器体已由与 BEGIN 配对的 END 闭合
	caseDepth := 0     // 触发器语句中尚未闭合的 CASE 层数
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			if !started {
				started, start = true, i
			}
			i = skipQuoted(sql, i)
		case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
			if j := strings.Index(sql[i+2:], "*/"); j >= 0 {
				i += j + 4
			} else {
				i = len(sql)
			}
		case c == ';':
			if started && (!trigger || bodyEnded) {
				out = append(out, span{start, i + 1})
				started = false
				trigger, bodyEnded, caseDepth = false, false, 0
			}
			i++
		case isSpace(c):
			i++
		default:
			if !started {
				started, start = true, i
				// 触发器开头以去掉注释后的文本判断（语句的第一个有效字符之前可能带注释）
				trigger = triggerHeadRe.MatchString(stripComments(sql[i:]))
				bodyEnded, caseDepth = false, 0
			}
			if trigger && isIdentByte(c) {
				j := i
				for j < len(sql) && isIdentByte(sql[j]) {
					j++
				}
				switch strings.ToUpper(sql[i:j]) {
				case "CASE":
					caseDepth++
				case "END":
					if caseDepth > 0 {
						caseDepth--
					} else {
						bodyEnded = true
					}
				}
				i = j
			} else {
				i++
			}
		}
	}
	if started {
		out = append(out, span{start, len(sql)})
	}
	return out
}

// StatementSpans 返回各语句在原文中的位置，供前端"执行光标所在语句"与
// 把报错位置映射回编辑器使用。空输入或只有空白与注释时返回空切片。
func StatementSpans(sql string) []Span {
	raw := scanSpans(sql)
	if len(raw) == 0 {
		return nil
	}
	// 字节下标 → UTF-16 下标：边界下标按出现顺序升序，一次遍历换算
	offs := make([]int, 0, len(raw)*2)
	for _, sp := range raw {
		offs = append(offs, sp.start, sp.end)
	}
	u16 := utf16Offsets(sql, offs)
	out := make([]Span, len(raw))
	for i := range raw {
		out[i] = Span{u16[2*i], u16[2*i+1]}
	}
	return out
}

// utf16Offsets 把升序的字节下标换算成 UTF-16 code unit 下标（增补平面的字符占 2 个）。
func utf16Offsets(s string, offs []int) []int {
	out := make([]int, len(offs))
	u, k := 0, 0
	resolve := func(byteIdx int) {
		for k < len(offs) && offs[k] <= byteIdx {
			out[k] = u
			k++
		}
	}
	for i, r := range s {
		resolve(i)
		n := utf16.RuneLen(r)
		if n < 1 {
			n = 1 // 非法 UTF-8 或孤立的代理项：按 1 计
		}
		u += n
	}
	resolve(len(s))
	return out
}
