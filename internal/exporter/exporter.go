// Package exporter 把查询结果流式导出为 CSV / JSON / XLSX（文档 6.6）。
// 规则：UTF-8；CSV 带 BOM 以便 Excel 正确识别；NULL 在 CSV 中为空、
// 在 JSON 中为 null；BLOB 以 Base64 输出，避免内容损坏；
// XLSX 保留数值/布尔类型（excelize 流式写入，无样式）。
// 内容一律先写入目标目录下的临时文件、全部写成功后再改名覆盖目标：
// 中途失败不会留下半截文件，目标位置原有的文件也保持不动。
package exporter

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// Querier 导出所需的最小查询接口。
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Result 导出结果。Truncated 是因超出目标格式的单元格上限而被截断的单元格数
// （只有 XLSX 会发生，见 xlsxMaxCellChars），前端据此给出提示。
type Result struct {
	Path      string `json:"path"`
	Rows      int64  `json:"rows"`
	Truncated int64  `json:"truncated,omitempty"`
}

// Options 导出选项。
type Options struct {
	// EscapeFormulas CSV 中以 = + - @ 或制表符、回车开头的文本前置一个单引号。
	// Excel 会把这类单元格当成公式执行（CSV 注入：危险函数与 DDE 载荷都以此触发），
	// 纯数字（+86…、-12.5）不是公式，原样写出；BLOB 的 Base64 不含公式所需的字符，不转义。
	// 导出文件要交给其他程序原样消费时可以关闭。
	EscapeFormulas bool

	// OnProgress 导出进度回调：每写出 progressEvery 行带上已写出行数调用一次（可为 nil）。
	// 总行数事先未知，调用方据此展示"已导出 N 行"。
	OnProgress func(rows int64)
}

// progressEvery 进度回调的间隔行数。
const progressEvery = 256

// Format 支持的导出格式。
const (
	FormatCSV  = "csv"
	FormatJSON = "json"
	FormatXLSX = "xlsx"
)

// ErrUnknownFormat 未知导出格式。
var ErrUnknownFormat = errors.New("不支持的导出格式（仅支持 csv / json / xlsx）")

// xlsxMaxRows XLSX 单个工作表最大行数（含表头）。
const xlsxMaxRows = 1048576

// xlsxMaxCellChars Excel 单个单元格的字符上限。超长内容 excelize 会静默截断，
// 这里先行截断并上报数量。
const xlsxMaxCellChars = 32767

// Export 按默认选项导出（CSV 转义公式前缀）。
func Export(ctx context.Context, q Querier, sqlText, format, path string) (Result, error) {
	return ExportWithOptions(ctx, q, sqlText, format, path, Options{EscapeFormulas: true})
}

// ExportWithOptions 把 sqlText 的查询结果流式写入 path，选项见 Options。
func ExportWithOptions(ctx context.Context, q Querier, sqlText, format, path string, opts Options) (Result, error) {
	switch format {
	case FormatCSV, FormatJSON, FormatXLSX:
	default:
		return Result{}, ErrUnknownFormat
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Result{}, fmt.Errorf("创建导出目录失败: %w", err)
	}

	rows, err := q.QueryContext(ctx, sqlText)
	if err != nil {
		return Result{}, fmt.Errorf("导出查询失败: %w", err)
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return Result{}, fmt.Errorf("读取导出列失败: %w", err)
	}

	// 临时文件名保留原扩展名：excelize 的 SaveAs 按扩展名决定输出格式
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	tmp, err := os.CreateTemp(dir, "."+strings.TrimSuffix(base, ext)+".*"+ext)
	if err != nil {
		return Result{}, fmt.Errorf("创建导出临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	// 任一步失败都删掉临时文件：目标位置（及其原有文件）不受影响
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	var result Result
	if format == FormatXLSX {
		// excelize 自己写文件：先关掉这个空临时文件
		if err := tmp.Close(); err != nil {
			return Result{}, fmt.Errorf("创建导出临时文件失败: %w", err)
		}
		result, err = writeXLSX(rows, columns, tmpName, opts.OnProgress)
	} else {
		result, err = writeStream(tmp, rows, columns, format, opts)
		if cerr := tmp.Close(); err == nil && cerr != nil {
			err = fmt.Errorf("写入导出文件失败: %w", cerr)
		}
	}
	if err != nil {
		return Result{}, err
	}
	// CreateTemp 建的是 0600，恢复成常规文件权限
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, path); err != nil {
		return Result{}, fmt.Errorf("写入导出文件失败（目标文件可能正被其他程序占用）: %w", err)
	}
	committed = true
	result.Path = path
	return result, nil
}

// writeStream 把结果集流式写入已打开的文件（CSV / JSON）。
func writeStream(f *os.File, rows *sql.Rows, columns []string, format string, opts Options) (Result, error) {
	writer := bufio.NewWriter(f)
	var count int64
	var err error

	if format == FormatCSV {
		count, err = writeCSV(writer, rows, columns, opts)
	} else {
		count, err = writeJSON(writer, rows, columns, opts.OnProgress)
	}
	if err != nil {
		return Result{}, err
	}
	if err := writer.Flush(); err != nil {
		return Result{}, fmt.Errorf("写入导出文件失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		return Result{}, fmt.Errorf("落盘导出文件失败: %w", err)
	}
	return Result{Rows: count}, nil
}

// writeXLSX 用 excelize 流式写入 XLSX：表头 + 逐行数据，保留类型。
func writeXLSX(rows *sql.Rows, columns []string, path string, onProgress func(int64)) (Result, error) {
	f := excelize.NewFile()
	defer f.Close()

	sheet := f.GetSheetName(0)
	sw, err := f.NewStreamWriter(sheet)
	if err != nil {
		return Result{}, fmt.Errorf("初始化 XLSX 流式写入失败: %w", err)
	}

	header := make([]interface{}, len(columns))
	for i, c := range columns {
		header[i] = excelize.Cell{Value: c}
	}
	if err := sw.SetRow("A1", header); err != nil {
		return Result{}, fmt.Errorf("写入 XLSX 表头失败: %w", err)
	}

	var count, truncated int64
	rowNum := 2
	for rows.Next() {
		if rowNum > xlsxMaxRows {
			return Result{}, fmt.Errorf("结果超过 XLSX 单表行数上限（%d 行），请改用 CSV / JSON 导出", xlsxMaxRows-1)
		}
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return Result{}, fmt.Errorf("读取导出数据失败: %w", err)
		}
		cells := make([]interface{}, len(values))
		for i, v := range values {
			val, cut := xlsxValue(v)
			if cut {
				truncated++
			}
			cells[i] = excelize.Cell{Value: val}
		}
		cellName, err := excelize.CoordinatesToCellName(1, rowNum)
		if err != nil {
			return Result{}, fmt.Errorf("计算单元格坐标失败: %w", err)
		}
		if err := sw.SetRow(cellName, cells); err != nil {
			return Result{}, fmt.Errorf("写入 XLSX 数据失败: %w", err)
		}
		count++
		rowNum++
		if onProgress != nil && count%progressEvery == 0 {
			onProgress(count)
		}
	}
	if err := rows.Err(); err != nil {
		return Result{}, fmt.Errorf("读取导出数据失败: %w", err)
	}

	if err := sw.Flush(); err != nil {
		return Result{}, fmt.Errorf("写出 XLSX 失败: %w", err)
	}
	if err := f.SaveAs(path); err != nil {
		return Result{}, fmt.Errorf("保存 XLSX 文件失败: %w", err)
	}
	return Result{Path: path, Rows: count, Truncated: truncated}, nil
}

// xlsxValue 把扫描值转为 excelize 支持的单元格值（BLOB 同 CSV/JSON 走 Base64；
// 文本原样写入完整内容，不做 UI 截断）。第二个返回值表示内容因超出 Excel
// 单元格上限而被截断或替换。
func xlsxValue(v any) (any, bool) {
	switch t := v.(type) {
	case nil:
		return nil, false
	case []byte:
		b64 := base64.StdEncoding.EncodeToString(t)
		if utf16Units(b64) > xlsxMaxCellChars {
			// 截断的 Base64 是一段看似合法的残缺数据，不如写明情况
			return fmt.Sprintf("[BLOB %d 字节：超出 Excel 单元格上限，请用 CSV / JSON 导出]", len(t)), true
		}
		return b64, false
	case string:
		return clipUTF16(t)
	case float64:
		if s, ok := nonFinite(t); ok {
			return s, false // 数字单元格写不了无穷值，按文本写出
		}
		return t, false
	case float32:
		if s, ok := nonFinite(float64(t)); ok {
			return s, false
		}
		return t, false
	case bool, int64, int, int32:
		return t, false
	default:
		return fmt.Sprintf("%v", t), false
	}
}

// clipUTF16 按 Excel 的计数方式（UTF-16 代码单元，代理对算 2 个）把文本截到
// 单元格上限以内，不会切坏字符。
func clipUTF16(s string) (string, bool) {
	if utf16Units(s) <= xlsxMaxCellChars {
		return s, false
	}
	var b strings.Builder
	units := 0
	for _, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > xlsxMaxCellChars {
			break
		}
		b.WriteRune(r)
		units += w
	}
	return b.String(), true
}

// utf16Units 返回字符串的 UTF-16 代码单元数。
func utf16Units(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// nonFinite 把 NaN / 无穷值转成文本（"NaN" / "Infinity" / "-Infinity"）。
// JSON 没有无穷值的表示法（json.Marshal 直接报错），XLSX 的数字单元格也写不了；
// 与 PostgreSQL 的做法一致，写成字符串以便与 NULL 区分。
func nonFinite(f float64) (string, bool) {
	switch {
	case math.IsNaN(f):
		return "NaN", true
	case math.IsInf(f, 1):
		return "Infinity", true
	case math.IsInf(f, -1):
		return "-Infinity", true
	}
	return "", false
}

func writeCSV(w io.Writer, rows *sql.Rows, columns []string, opts Options) (int64, error) {
	// UTF-8 BOM：避免 Excel 打开 UTF-8 CSV 乱码
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return 0, err
	}
	cw := csv.NewWriter(w)
	// 表头也是文本：恶意列名同样可能成为公式注入的载体
	header := make([]string, len(columns))
	for i, c := range columns {
		header[i] = c
		if opts.EscapeFormulas {
			header[i] = escapeFormula(c)
		}
	}
	if err := cw.Write(header); err != nil {
		return 0, fmt.Errorf("写入 CSV 表头失败: %w", err)
	}

	var count int64
	for rows.Next() {
		encoded, err := scanRow(rows, len(columns), opts.EscapeFormulas)
		if err != nil {
			return count, err
		}
		if err := cw.Write(encoded); err != nil {
			return count, fmt.Errorf("写入 CSV 数据失败: %w", err)
		}
		count++
		if opts.OnProgress != nil && count%progressEvery == 0 {
			opts.OnProgress(count)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return count, fmt.Errorf("写入 CSV 失败: %w", err)
	}
	if err := rows.Err(); err != nil {
		return count, fmt.Errorf("读取导出数据失败: %w", err)
	}
	return count, nil
}

func writeJSON(w io.Writer, rows *sql.Rows, columns []string, onProgress func(int64)) (int64, error) {
	if _, err := w.Write([]byte("[\n")); err != nil {
		return 0, err
	}

	var count int64
	for rows.Next() {
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return count, fmt.Errorf("读取导出数据失败: %w", err)
		}

		if count > 0 {
			if _, err := w.Write([]byte(",\n")); err != nil {
				return count, err
			}
		}
		if _, err := w.Write([]byte("  {")); err != nil {
			return count, err
		}
		for i, v := range values {
			if i > 0 {
				if _, err := w.Write([]byte(", ")); err != nil {
					return count, err
				}
			}
			keyJSON, _ := json.Marshal(columns[i])
			valJSON, err := json.Marshal(jsonValue(v))
			if err != nil {
				return count, fmt.Errorf("序列化导出数据失败: %w", err)
			}
			if _, err := w.Write(append(append(keyJSON, ':'), valJSON...)); err != nil {
				return count, err
			}
		}
		if _, err := w.Write([]byte("}")); err != nil {
			return count, err
		}
		count++
		if onProgress != nil && count%progressEvery == 0 {
			onProgress(count)
		}
	}
	if err := rows.Err(); err != nil {
		return count, fmt.Errorf("读取导出数据失败: %w", err)
	}

	if _, err := w.Write([]byte("\n]\n")); err != nil {
		return count, err
	}
	return count, nil
}

func scanRow(rows *sql.Rows, n int, escape bool) ([]string, error) {
	values := make([]any, n)
	ptrs := make([]any, n)
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, fmt.Errorf("读取导出数据失败: %w", err)
	}
	out := make([]string, n)
	for i, v := range values {
		out[i] = csvValue(v, escape)
	}
	return out, nil
}

// csvValue 单元格转 CSV 文本。escape 为 true 时只对文本值做公式前缀转义：
// BLOB 的 Base64 可能以 + 开头，加了单引号就不再是合法的 Base64。
func csvValue(v any, escape bool) string {
	switch t := v.(type) {
	case nil:
		return "" // NULL 输出为空（文档 6.6）
	case []byte:
		return base64.StdEncoding.EncodeToString(t)
	case string:
		if escape {
			return escapeFormula(t)
		}
		return t
	case float64:
		return formatFloat(t)
	case float32:
		return formatFloat(float64(t))
	default:
		return fmt.Sprintf("%v", t)
	}
}

// formatFloat CSV 里的浮点数：1e-6 ≤ |x| < 1e21 用普通记数法（1000000 而不是 1e+06，
// 与 JavaScript 的规则一致），其余用科学计数法；两种形式都取能无损往返的最短十进制表示。
func formatFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "+Inf"
	case math.IsInf(f, -1):
		return "-Inf"
	}
	e := strconv.FormatFloat(f, 'e', -1, 64)
	exp, _ := strconv.Atoi(e[strings.IndexByte(e, 'e')+1:])
	if exp >= -6 && exp < 21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return e
}

// escapeFormula 见 Options.EscapeFormulas。Excel 把以 = + - @ 开头的单元格当公式，
// OWASP 的清单还包括开头的制表符与回车。
func escapeFormula(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '@', '\t', '\r':
		return "'" + s
	case '+', '-':
		if isPlainNumber(s) {
			return s
		}
		return "'" + s
	}
	return s
}

// isPlainNumber 判断整段文本是否是一个普通的十进制数字（可带符号、小数点、指数）。
func isPlainNumber(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := 0
	for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		digits++
	}
	if i < len(s) && s[i] == '.' {
		for i++; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		exp := 0
		for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
			exp++
		}
		if exp == 0 {
			return false
		}
	}
	return i == len(s)
}

// jsonValue 与 csvValue/xlsxValue 对称：导出文件是交付物，必须写原始完整值，
// 严禁复用 cell.Encode（那是 UI 展示协议，会截断大文本并泄漏 __kind 标记）。
// 数值类型交由 json.Marshal 全精度输出（int64 不会丢精度）；无穷值写成字符串，见 nonFinite。
func jsonValue(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case []byte:
		return base64.StdEncoding.EncodeToString(t)
	case float64:
		if s, ok := nonFinite(t); ok {
			return s
		}
		return t
	case float32:
		if s, ok := nonFinite(float64(t)); ok {
			return s
		}
		return t
	case string, bool, int64, int, int32:
		return t
	default:
		return fmt.Sprintf("%v", t)
	}
}
