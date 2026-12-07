// Package csvimport 把 CSV 文件导入 SQLite 表（V1.2）。
// 规则：编码自动识别（BOM → UTF-8 / UTF-16；无 BOM 时不是合法 UTF-8 就按 GBK），
// 也可由用户指定 UTF-8 / GBK / UTF-16；分隔符自动识别（逗号/分号/制表符），也可指定；
// V2.5 起通用类型与事务引擎位于 internal/tabular，本包只负责 CSV 解析。
package csvimport

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/redjack/redsqlite/internal/tabular"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// 编码取值（Options.Encoding；Preview.Encoding 另外会报告 utf-16le / utf-16be）。
const (
	EncodingUTF8  = "utf-8"
	EncodingGBK   = "gbk"
	EncodingUTF16 = "utf-16"
)

// utf8SampleSize 自动识别编码时考察的文件开头字节数。
const utf8SampleSize = 64 << 10

// Options CSV 解析选项。零值即全部自动识别。
type Options struct {
	Encoding string // 空 = 自动识别；其余见 EncodingUTF8 / EncodingGBK / EncodingUTF16
	Delim    string // 空 = 自动识别；否则是单个字符（"\t" 为制表符）
}

// Parse 打开 CSV 文件并返回预览：前 tabular.PreviewRows 行数据、实际使用的编码与分隔符，
// 以及按开头若干行推断的列定义（Inferred，供"导入到新表"预填）。hasHeader 为 true 时首行作为列名。
func Parse(path string, hasHeader bool, opts Options) (tabular.Preview, error) {
	f, reader, delim, encoding, err := open(path, opts)
	if err != nil {
		return tabular.Preview{}, err
	}
	defer f.Close()

	preview := tabular.Preview{Delim: delim, Encoding: encoding}
	if hasHeader {
		header, err := reader.Read()
		if err == io.EOF {
			return tabular.Preview{}, fmt.Errorf("CSV 文件为空")
		}
		if err != nil {
			return tabular.Preview{}, fmt.Errorf("读取表头失败: %w", err)
		}
		preview.Columns = tabular.DedupeColumns(header)
	} else {
		// 先读一行判断列数，再放回预览行
		first, err := reader.Read()
		if err == io.EOF {
			return tabular.Preview{}, fmt.Errorf("CSV 文件为空")
		}
		if err != nil {
			return tabular.Preview{}, fmt.Errorf("读取数据失败: %w", err)
		}
		for i := range first {
			preview.Columns = append(preview.Columns, fmt.Sprintf("c%d", i+1))
		}
		preview.Rows = append(preview.Rows, first)
	}

	for len(preview.Rows) < tabular.PreviewRows {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return tabular.Preview{}, fmt.Errorf("读取数据失败（第 %d 行附近）: %w", len(preview.Rows)+2, err)
		}
		preview.Rows = append(preview.Rows, rec)
	}

	// 预览之后继续读到推断上限：只用于类型推断，不放进预览。读到了预览之外的行即说明文件还有更多行。
	sample := append([][]string(nil), preview.Rows...)
	for len(sample) < tabular.InferRows {
		rec, err := reader.Read()
		if err != nil {
			break // 文件读完，或后面的行有格式问题——推断只用手头已有的行
		}
		sample = append(sample, rec)
	}
	preview.Truncated = len(sample) > len(preview.Rows)
	preview.Inferred = tabular.InferColumns(preview.Columns, sample)
	return preview, nil
}

// Import 在单个事务中把 CSV 数据插入目标表（V2.5：引擎在 tabular 包）。
// 编码与分隔符取自请求，与预览时用的选项保持一致。
func Import(ctx context.Context, db *sql.DB, req tabular.ImportRequest, progress func(inserted int64)) (tabular.Result, error) {
	f, reader, _, _, err := open(req.Path, Options{Encoding: req.Encoding, Delim: req.Delim})
	if err != nil {
		return tabular.Result{}, err
	}
	defer f.Close()

	if req.HasHeader {
		if _, err := reader.Read(); err != nil {
			return tabular.Result{}, fmt.Errorf("跳过表头失败: %w", err)
		}
	}

	return tabular.Import(ctx, db, req, func() ([]string, error) {
		rec, err := reader.Read()
		if err == io.EOF {
			return nil, io.EOF
		}
		return rec, err
	}, progress)
}

// open 打开 CSV 并构造解码、选好分隔符之后的 csv.Reader。
func open(path string, opts Options) (*os.File, *csv.Reader, string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("无法读取 CSV 文件: %w", err)
	}
	text, encoding, err := decodeReader(bufio.NewReader(f), opts.Encoding)
	if err != nil {
		f.Close()
		return nil, nil, "", "", err
	}
	buffered := bufio.NewReader(text)
	delim, err := chooseDelimiter(buffered, opts.Delim)
	if err != nil {
		f.Close()
		return nil, nil, "", "", err
	}
	reader := csv.NewReader(buffered)
	reader.Comma = delim
	reader.LazyQuotes = true
	return f, reader, string(delim), encoding, nil
}

// decodeReader 按指定或识别出的编码把文件内容转成 UTF-8，返回解码后的流与实际使用的编码名。
// 带 BOM 的文件以 BOM 为准（带 BOM 就不可能是别的编码）；没有 BOM 时按用户的选择，
// 自动识别则看开头一段是不是合法 UTF-8，不是就按 GBK（中文 Windows 的默认代码页）。
func decodeReader(r *bufio.Reader, want string) (io.Reader, string, error) {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "auto" {
		want = ""
	}
	switch want {
	case "", "auto", EncodingUTF8, EncodingGBK, EncodingUTF16:
	default:
		return nil, "", fmt.Errorf("不支持的编码 %q（可选 utf-8 / gbk / utf-16）", want)
	}

	if head, _ := r.Peek(4); len(head) >= 2 {
		switch {
		case len(head) >= 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF:
			_, _ = r.Discard(3)
			return r, EncodingUTF8, nil
		case head[0] == 0xFF && head[1] == 0xFE:
			dec := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder()
			return transform.NewReader(r, dec), "utf-16le", nil
		case head[0] == 0xFE && head[1] == 0xFF:
			dec := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder()
			return transform.NewReader(r, dec), "utf-16be", nil
		}
	}

	switch want {
	case EncodingGBK:
		return transform.NewReader(r, simplifiedchinese.GBK.NewDecoder()), EncodingGBK, nil
	case EncodingUTF16:
		// 没有 BOM 的 UTF-16 按 Windows 惯例当作小端
		dec := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder()
		return transform.NewReader(r, dec), "utf-16le", nil
	}
	// 只有自动识别才试探：用户明确选了 UTF-8 就按 UTF-8 读，哪怕内容不是
	if want == "" && !looksUTF8(r) {
		return transform.NewReader(r, simplifiedchinese.GBK.NewDecoder()), EncodingGBK, nil
	}
	return r, EncodingUTF8, nil
}

// looksUTF8 判断文件开头一段是否为合法 UTF-8（不消费数据）。
func looksUTF8(r *bufio.Reader) bool {
	sample, _ := r.Peek(utf8SampleSize)
	if len(sample) == 0 || utf8.Valid(sample) {
		return true
	}
	// 样本末尾可能切在多字节字符中间：去掉结尾最多 3 个字节再看
	for cut := 1; cut <= 3 && cut < len(sample); cut++ {
		if utf8.Valid(sample[:len(sample)-cut]) {
			return true
		}
	}
	return false
}

// chooseDelimiter 采用用户指定的分隔符（必须是单个字符，且不能与 CSV 语法冲突），否则自动识别。
func chooseDelimiter(r *bufio.Reader, want string) (rune, error) {
	// 不做 TrimSpace：制表符与空格本身就是合法的分隔符
	if want == "" {
		return detectDelimiter(r)
	}
	runes := []rune(want)
	if len(runes) != 1 {
		return 0, fmt.Errorf("分隔符只能是单个字符，收到 %q", want)
	}
	switch runes[0] {
	case '"', '\r', '\n', 0:
		return 0, fmt.Errorf("分隔符 %q 不能使用", want)
	}
	return runes[0], nil
}

// detectDelimiter 读取首行，按出现次数最多的候选分隔符判定。
func detectDelimiter(r *bufio.Reader) (rune, error) {
	line, err := r.Peek(4096)
	if err != nil && len(line) == 0 {
		return 0, fmt.Errorf("读取 CSV 首行失败: %w", err)
	}
	// 截断到换行
	if idx := indexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	candidates := []byte{',', ';', '\t'}
	best := byte(',')
	bestCount := -1
	for _, c := range candidates {
		n := countByte(line, c)
		if n > bestCount {
			best = c
			bestCount = n
		}
	}
	return rune(best), nil
}

func countByte(b []byte, target byte) int {
	n := 0
	for _, c := range b {
		if c == target {
			n++
		}
	}
	return n
}

func indexByte(b []byte, target byte) int {
	for i, c := range b {
		if c == target {
			return i
		}
	}
	return -1
}
