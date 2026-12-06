// Package sqliteutil 提供 SQL 文本分析：去除注释、识别语句类型、
// 多语句检测与危险操作检测（文档 6.5 / 13.2）。
package sqliteutil

import (
	"errors"
	"regexp"
	"strings"
)

// SQLKind 语句类型。
type SQLKind int

const (
	KindInvalid SQLKind = iota // 空语句或无法识别
	KindQuery                  // SELECT / WITH / VALUES / PRAGMA / EXPLAIN
	KindExec                   // INSERT / UPDATE / DELETE / DDL / 其他写入
)

// ErrMultipleStatements V1 单语句执行入口仍拒绝多语句；
// 多语句由 ExecuteBatch 走专门的事务路径（V1.2）。
var ErrMultipleStatements = errors.New("一次只能执行一条 SQL 语句")

// ErrEmptySQL 空 SQL。
var ErrEmptySQL = errors.New("SQL 不能为空")

// stripComments 去除 -- 行注释与 /* */ 块注释，保留字符串字面量与
// 引号标识符内部的内容。返回剩余文本（注释替换为空格）。
func stripComments(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	i := 0
	for i < len(sql) {
		c := sql[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			// 原样保留字符串/标识符，处理转义（'' 与 ""）
			quote := c
			b.WriteByte(c)
			i++
			for i < len(sql) {
				b.WriteByte(sql[i])
				if sql[i] == quote {
					if i+1 < len(sql) && sql[i+1] == quote {
						b.WriteByte(sql[i+1])
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
		case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
		case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
			i += 2
			for i+1 < len(sql) && !(sql[i] == '*' && sql[i+1] == '/') {
				i++
			}
			if i+1 < len(sql) {
				i += 2
			}
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// Normalize 返回去除注释、首尾空白与结尾分号的 SQL。
func Normalize(sql string) string {
	s := stripComments(sql)
	s = strings.TrimSpace(s)
	for strings.HasSuffix(s, ";") {
		s = strings.TrimSpace(strings.TrimSuffix(s, ";"))
	}
	return s
}

// FirstKeyword 返回规范化后语句的首个关键字（大写）。
func FirstKeyword(sql string) string {
	s := Normalize(sql)
	if s == "" {
		return ""
	}
	// 去掉开头的括号（例如 ((SELECT 1))）
	s = strings.TrimLeft(s, "( \t\r\n")
	var b strings.Builder
	for _, r := range s {
		if unicodeIsIdent(r) {
			b.WriteRune(unicodeToUpper(r))
		} else {
			break
		}
	}
	return b.String()
}

// Classify 根据首关键字判断语句类型（文档 6.5：不能只看前缀，
// 需先去注释与空白；WITH 前缀按 CTE 之后的主语句判断——WITH … DELETE
// 同样会改数据，按查询执行会改了数据却不按写入反馈）。
// 写入语句带 RETURNING 时有结果集返回，归为查询（执行上才能取回返回行）。
func Classify(sql string) SQLKind {
	kw := FirstKeyword(skipCte(Normalize(sql)))
	switch kw {
	case "SELECT", "WITH", "VALUES", "PRAGMA", "EXPLAIN", "TABLE":
		return KindQuery
	case "":
		return KindInvalid
	default:
		if IsWriteReturning(sql) {
			return KindQuery
		}
		return KindExec
	}
}

// IsWriteReturning 判断语句是否为"带 RETURNING 的写入"：主语句是 INSERT/UPDATE/DELETE/
// REPLACE（可带 WITH 前缀）且顶层出现 RETURNING 子句（引号内与括号内的不算）。
// 这类语句既改数据又返回行——按写入执行会把返回行丢掉并显示"影响 0 行"。
func IsWriteReturning(sql string) bool {
	s := Normalize(sql)
	switch FirstKeyword(skipCte(s)) {
	case "INSERT", "UPDATE", "DELETE", "REPLACE":
		return hasTopLevelKeyword(s, "returning")
	}
	return false
}

// CountStatements 统计非空语句数量，分号必须位于字符串/注释之外；
// 触发器体内的分号不算语句边界（见 SplitStatements）。
func CountStatements(sql string) int {
	return len(SplitStatements(sql))
}

// ValidateSingle 校验 SQL 非空且为单条语句。
func ValidateSingle(sql string) (string, error) {
	n := Normalize(sql)
	if n == "" {
		return "", ErrEmptySQL
	}
	if CountStatements(sql) > 1 {
		return "", ErrMultipleStatements
	}
	return n, nil
}

// triggerHeadRe 识别触发器语句的开头（CREATE [TEMP|TEMPORARY] TRIGGER）。
var triggerHeadRe = regexp.MustCompile(`(?i)^\s*CREATE\s+(?:TEMP(?:ORARY)?\s+)?TRIGGER\b`)

// SplitStatements 按分号拆分为多条语句（V1.2 多语句执行）。
// 分号必须位于字符串与注释之外；注释会被去除，返回的语句均已
// 去除首尾空白与结尾分号，空语句不会出现。空输入返回空切片。
//
// 触发器（CREATE [TEMP|TEMPORARY] TRIGGER … BEGIN … END）体内也有分号：
// 识别到触发器开头后，只有与 BEGIN 配对的顶层 END 之后的分号才是语句结束。
// 体内 CASE … END 的 END 不闭合触发器体（按 CASE 深度抵消），引号内的
// 关键字不参与计数。
func SplitStatements(sql string) []string {
	s := stripComments(sql)
	var out []string
	start := -1
	trigger := false   // 当前语句是触发器：体内的分号不断句
	bodyEnded := false // 触发器体已由与 BEGIN 配对的 END 闭合
	caseDepth := 0     // 触发器语句中尚未闭合的 CASE 层数
	flush := func(end int) {
		if start < 0 {
			return
		}
		stmt := strings.TrimSpace(s[start:end])
		stmt = strings.TrimSpace(strings.TrimSuffix(stmt, ";"))
		if stmt != "" {
			out = append(out, stmt)
		}
		start = -1
	}
	for i := 0; i < len(s); {
		c := s[i]
		if start < 0 {
			if c == ';' || isSpace(c) {
				i++
				continue
			}
			start = i
			trigger = triggerHeadRe.MatchString(s[i:])
			bodyEnded = false
			caseDepth = 0
		}
		switch {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			i = skipQuoted(s, i)
		case trigger && isIdentByte(c):
			j := i
			for j < len(s) && isIdentByte(s[j]) {
				j++
			}
			switch strings.ToUpper(s[i:j]) {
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
		case c == ';':
			if !trigger || bodyEnded {
				flush(i + 1)
			}
			i++
		default:
			i++
		}
	}
	flush(len(s))
	return out
}

// skipQuoted 跳过 s[i] 处引号开始的字符串字面量 / 引号标识符
// （单引号、双引号、反引号以双写引号转义；[ … ] 以右方括号结束、无转义），
// 返回结束引号之后的下标；引号未闭合时返回 len(s)。
func skipQuoted(s string, i int) int {
	quote := s[i]
	closing := quote
	if quote == '[' {
		closing = ']'
	}
	i++
	for i < len(s) {
		if s[i] == closing {
			if quote != '[' && i+1 < len(s) && s[i+1] == quote {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(s)
}

// skipCte 跳过语句开头的 WITH 子句（公共表表达式），返回其后的主语句文本；
// 不以 WITH 开头时原样返回。CTE 形如：
//
//	WITH [RECURSIVE] 名 [(列, …)] AS [NOT] [MATERIALIZED] ( 查询 ) [, 名 … AS ( … )]
//
// 只有紧跟 AS [NOT] [MATERIALIZED] 的括号才是 CTE 体（列清单的括号不是）；
// 体按配对括号整体跳过，其中的关键字（WHERE 等）不参与主语句的判断。
// 括号不闭合时返回空串。
func skipCte(s string) string {
	if FirstKeyword(s) != "WITH" {
		return s
	}
	afterAs := false // 刚遇到 AS（其后可跟 NOT / MATERIALIZED）：下一个括号是 CTE 体
	depth := 0
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			i = skipQuoted(s, i)
		case c == '(':
			if depth == 0 && afterAs {
				end := matchingParen(s, i)
				if end < 0 {
					return ""
				}
				for end < len(s) && isSpace(s[end]) {
					end++
				}
				afterAs = false
				if end < len(s) && s[end] == ',' {
					i = end + 1 // 还有下一个 CTE
					continue
				}
				return s[end:]
			}
			depth++
			afterAs = false
			i++
		case c == ')':
			if depth > 0 {
				depth--
			}
			afterAs = false
			i++
		case isIdentByte(c):
			j := i
			for j < len(s) && isIdentByte(s[j]) {
				j++
			}
			word := strings.ToUpper(s[i:j])
			switch {
			case word == "AS":
				afterAs = true
			case afterAs && (word == "NOT" || word == "MATERIALIZED"):
				// AS [NOT] MATERIALIZED ( … )：CTE 体仍待出现
			default:
				afterAs = false
			}
			i = j
		case isSpace(c):
			i++
		default:
			afterAs = false
			i++
		}
	}
	return ""
}

// matchingParen 返回与 s[i] 处左括号配对的右括号之后的下标
// （跳过引号内的括号与嵌套括号）；不闭合时返回 -1。
func matchingParen(s string, i int) int {
	depth := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			i = skipQuoted(s, i)
		case c == '(':
			depth++
			i++
		case c == ')':
			depth--
			i++
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return -1
}

// IsTransactionControl 判断语句是否为显式事务控制
// （BEGIN/COMMIT/ROLLBACK/SAVEPOINT/RELEASE/END）。
// 多语句批量执行由服务层统一包事务，混入这些语句会破坏回滚语义。
func IsTransactionControl(sql string) bool {
	switch FirstKeyword(sql) {
	case "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "END":
		return true
	}
	return false
}

// DangerousReport 简单关键字检测的结果（文档 13.2：
// 仅作提示用途，不是完整 SQL 解析器）。
type DangerousReport struct {
	Dangerous bool
	Reason    string
}

// AnalyzeDangerous 检测 DROP / TRUNCATE(不支持) / VACUUM / ALTER / ATTACH /
// DELETE 以及无 WHERE 的 UPDATE / INSERT OR REPLACE（含 REPLACE INTO 别名）。
// WITH 开头的语句按 CTE 之后的主语句判断，关键字比较忽略大小写。
func AnalyzeDangerous(sql string) DangerousReport {
	s := Normalize(sql)
	if s == "" {
		return DangerousReport{}
	}
	main := skipCte(s)
	kw := FirstKeyword(main)
	switch kw {
	case "DROP":
		return DangerousReport{true, "DROP 语句将删除数据库对象，且无法自动恢复"}
	case "VACUUM":
		return DangerousReport{true, "VACUUM 将重建数据库文件，大库可能耗时较长"}
	case "ALTER":
		return DangerousReport{true, "ALTER 语句将修改表结构"}
	case "ATTACH", "DETACH":
		return DangerousReport{true, "ATTACH/DETACH 将改变数据库连接布局"}
	case "DELETE":
		if !hasTopLevelWhere(main) {
			return DangerousReport{true, "DELETE 没有 WHERE 条件，将删除整表数据"}
		}
		return DangerousReport{true, "DELETE 将删除数据行"}
	case "UPDATE":
		if !hasTopLevelWhere(main) {
			return DangerousReport{true, "UPDATE 没有 WHERE 条件，将更新整表数据"}
		}
	case "INSERT":
		if insertReplaceRe.MatchString(main) {
			return DangerousReport{true, "REPLACE 语句可能覆盖已有数据行"}
		}
	case "REPLACE":
		return DangerousReport{true, "REPLACE 语句可能覆盖已有数据行"}
	}
	return DangerousReport{}
}

// insertReplaceRe 识别主语句开头的 INSERT OR REPLACE（忽略大小写与中间空白）。
var insertReplaceRe = regexp.MustCompile(`(?i)^INSERT\s+OR\s+REPLACE\b`)

// hasTopLevelWhere 检测语句顶层是否出现 WHERE 关键字。UPDATE/DELETE 只有顶层 WHERE
// 才限定作用行——把子查询或字符串里的 WHERE 误算进来会漏掉"整表操作"提示。
func hasTopLevelWhere(s string) bool {
	return hasTopLevelKeyword(s, "where")
}

// hasTopLevelKeyword 检测语句顶层是否出现关键字 kw（传入小写）：跳过字符串字面量、
// 引号标识符与括号（子查询）内部。
func hasTopLevelKeyword(s string, kw string) bool {
	depth := 0
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			i = skipQuoted(s, i)
			continue
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case depth == 0 && (c|0x20) == kw[0] && matchKeywordAt(s, i, kw):
			return true
		}
		i++
	}
	return false
}

// matchKeywordAt 判断 s[i:] 是否以关键字 kw 开头（忽略大小写），
// 且前后都不是标识符字符（避免命中 whereX / xwhere 这类标识符）。
func matchKeywordAt(s string, i int, kw string) bool {
	if i > 0 && isIdentByte(s[i-1]) {
		return false
	}
	end := i + len(kw)
	if end > len(s) {
		return false
	}
	for j := 0; j < len(kw); j++ {
		if s[i+j]|0x20 != kw[j] {
			return false
		}
	}
	return end >= len(s) || !isIdentByte(s[end])
}

// isIdentByte 判断是否为标识符字节（UTF-8 多字节尾部保守视为标识符字符）。
func isIdentByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') || c > 127
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v'
}

func unicodeIsIdent(r rune) bool {
	return r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') || r > 127
}

func unicodeToUpper(r rune) rune {
	if r >= 'a' && r <= 'z' {
		return r - 32
	}
	return r
}
