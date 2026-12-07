// Package identifier 提供 SQLite 标识符的安全引用，
// 防止表名/列名拼接引起的 SQL 注入（文档 13.1）。
package identifier

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrEmpty 标识符为空。
var ErrEmpty = errors.New("标识符不能为空")

// ErrInvalidCharacter 标识符包含非法字符。
var ErrInvalidCharacter = errors.New("标识符包含非法字符")

// Quote 返回带双引号且转义了内部双引号的标识符。
// 例：users -> "users"；a"b -> "a""b"。
func Quote(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// Validate 校验用户新建的名字仅包含白名单字符（字母、数字、下划线、中文、空格、$、#、-、点）。
// 拒绝控制字符、引号、分号等可能破坏 SQL 结构的字符。
// 校验通过后再 Quote，双引号被直接拒绝而不是转义，进一步收紧面。
// 引用数据库里已有的对象（排序/筛选/编辑的列名等）用 ValidateExisting。
func Validate(name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrEmpty
	}
	for _, r := range name {
		if !isAllowedRune(r) {
			return ErrInvalidCharacter
		}
	}
	return nil
}

// ValidateAndQuote 校验并安全引用标识符（用户新建的名字走这里）。
func ValidateAndQuote(name string) (string, error) {
	if err := Validate(name); err != nil {
		return "", err
	}
	return Quote(name), nil
}

// ValidateExisting 校验"已存在于数据库中"的标识符（已有表/列/索引名），只要求能安全
// 引用：非空且不含控制字符。SQLite 的标识符几乎可以是任意字符——经 SQL 页或外部
// 工具建出的 count+1、金额（元）、a[0] 这类列名是合法的，字符白名单会把它们挡在
// 排序/筛选/编辑之外。安全性由 Quote 的双引号转义保证，不依赖字符白名单；控制字符
// 仍拒绝（NUL 会被底层 C 字符串截断，换行等会污染语句文本与日志）。
// 调用约定：只用于引用已有对象；用户新建的名字走 Validate 白名单。
func ValidateExisting(name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrEmpty
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return ErrInvalidCharacter
		}
	}
	return nil
}

// QuoteExisting 校验并安全引用已存在的标识符，见 ValidateExisting。
func QuoteExisting(name string) (string, error) {
	if err := ValidateExisting(name); err != nil {
		return "", err
	}
	return Quote(name), nil
}

// Sanitize 把任意名字改写成能通过 Validate 的形式：白名单以外的字符替换为 _，
// 再按 MaxIdent 字节在字符边界截断。用于由已有对象名派生的新名字
// （重建临时表名、自动索引名）——已有名字可能含白名单以外的字符或多字节字符，
// 按字节截断还会切出半个字符。
func Sanitize(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if isAllowedRune(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	return Clip(b.String(), MaxIdent)
}

// Suggest 把任意来源的名字（CSV 表头等）改写成适合作为新建名字的形式：
// 与 Sanitize 一样只保留白名单字符，但连续的被替换字符折成一个 _，且只去掉因替换
// 而产生的首尾 _（"金额(元)" → "金额_元"，"_id" 原样保留），最后按 MaxIdent 截断。
// 结果不保证非空与唯一，由调用方兜底（见 tabular.DedupeColumns）。
func Suggest(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	pending := false // 有一段被替换的字符还没写出 _
	edge := true     // 还在开头：开头的被替换字符不产生 _
	for _, r := range name {
		if isAllowedRune(r) {
			if pending && !edge {
				b.WriteByte('_')
			}
			pending = false
			edge = false
			b.WriteRune(r)
			continue
		}
		pending = true
	}
	// 结尾的被替换字符同样不产生 _
	return Clip(b.String(), MaxIdent)
}

// MaxIdent 派生名字的字节上限（不超过 schemadsl 的名称长度限制）。
const MaxIdent = 128

// Clip 按字节上限在字符边界截断字符串。
func Clip(name string, maxBytes int) string {
	if len(name) <= maxBytes {
		return name
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return name[:cut]
}

// isAllowedRune 判断单个字符是否在新建名字的字符白名单内。
func isAllowedRune(r rune) bool {
	switch {
	case unicode.IsLetter(r) || unicode.IsDigit(r):
		return true
	case r == '_' || r == '$' || r == '#' || r == '-' || r == '.' || r == ' ':
		return true
	}
	return false
}

// RowidName 无主键表使用 rowid 定位行时，结果集中暴露的列名。
const RowidName = "__rowid__"
