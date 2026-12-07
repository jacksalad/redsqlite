package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/identifier"
)

// TransferRepository 跨连接表传输引擎（V3.0）。源/目标是两个独立连接，
// 各自独立事务（绝无跨库事务）；数据按"读一批 → 关闭结果集 → 写一批"
// 流水执行，同一路径传输（同一连接）也不会占死唯一连接。
type TransferRepository struct {
	store     *Store
	sourceID  string
	targetID  string
	sourceSch *SchemaRepository
	targetSch *SchemaRepository
}

// NewTransferRepository 创建绑定源/目标连接的传输引擎。
func NewTransferRepository(store *Store, sourceConnID, targetConnID string) *TransferRepository {
	return &TransferRepository{
		store:     store,
		sourceID:  sourceConnID,
		targetID:  targetConnID,
		sourceSch: NewSchemaRepository(store, sourceConnID),
		targetSch: NewSchemaRepository(store, targetConnID),
	}
}

// ---------- DDL 表名改写 ----------

// createTableNameRe 匹配 CREATE TABLE 头部的表名，支持四种引用形式（双引号/方括号/
// 反引号/裸）。裸标识符按 SQLite 规则允许任意非 ASCII 字符（中文表名不加引号也合法）。
var createTableNameRe = regexp.MustCompile(
	`(?is)^(\s*CREATE\s+(?:TEMP(?:ORARY)?\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?)` +
		`("((?:[^"]|"")+)"|\[([^\]]+)\]|` + "`([^`]+)`" +
		`|([A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_$\x{80}-\x{10FFFF}]*))`)

// rewriteCreateTableName 把 CREATE TABLE 原文中的表名替换为新表名（保持其余原文不变）。
func rewriteCreateTableName(ddl, newName string) (string, error) {
	quoted, err := identifier.ValidateAndQuote(newName)
	if err != nil {
		return "", fmt.Errorf("目标表名非法: %w", err)
	}
	m := createTableNameRe.FindStringSubmatch(strings.TrimSpace(ddl))
	if m == nil {
		return "", fmt.Errorf("无法解析源表的建表语句（表名改写失败）")
	}
	return m[1] + quoted + strings.TrimSpace(ddl)[len(m[0]):], nil
}

// rewriteSelfReferences 把建表语句里指向本表的外键（REFERENCES <源表名>）改为指向新表名。
// 只在改名传输时需要：自引用外键的父表就是这张表自己，表名变了引用不变，目标库里的
// 外键就指向一个不存在的旧表名。按词法扫描（跳过注释与引号内的内容），只认
// REFERENCES 关键字，其后的表名（可带 schema. 前缀）与源表名一致才替换；引用其他表的
// 外键原样保留。词法上有问题时返回 false，由调用方整体回滚。
func rewriteSelfReferences(ddl, sourceTable, quotedNew string) (string, bool) {
	s := ddl
	n := len(s)
	i := 0
	last := 0
	var b strings.Builder
	for i < n {
		c := s[i]
		switch {
		case isSQLSpace(c):
			i++
		case c == '-' && i+1 < n && s[i+1] == '-':
			for i < n && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return "", false
			}
			i += j + 4
		case c == '\'', c == '"', c == '`':
			j := scanQuoted(s, i)
			if j < 0 {
				return "", false
			}
			i = j
		case c == '[':
			j := strings.IndexByte(s[i+1:], ']')
			if j < 0 {
				return "", false
			}
			i += j + 2
		case isBareIdentStart(c):
			start := i
			j := i + 1
			for j < n && isBareIdentPart(s[j]) {
				j++
			}
			i = j
			if !strings.EqualFold(s[start:j], "REFERENCES") {
				continue
			}
			// REFERENCES 之后的表名：逐段读 ident（. ident）*，最后一段才是表名；
			// 以点结尾的残缺名字不处理
			pos := skipSpaceAndComments(s, j)
			segStart, nameEnd := pos, -1
			var name string
			complete := false
			for pos <= n {
				v, e, ok := scanIdentifier(s, pos)
				if !ok {
					break
				}
				segStart, nameEnd, name = pos, e, v
				next := skipSpaceAndComments(s, e)
				if next < n && s[next] == '.' {
					pos = next + 1
					continue
				}
				complete = true
				break
			}
			if !complete || !strings.EqualFold(name, sourceTable) {
				continue
			}
			b.WriteString(s[last:segStart])
			b.WriteString(quotedNew)
			last = nameEnd
			i = nameEnd
		default:
			i++
		}
	}
	b.WriteString(s[last:])
	return b.String(), true
}

// rewriteOnTarget 把 CREATE INDEX / CREATE TRIGGER 语句头部 `ON <表>` 的表名替换为新表名。
// 从左到右按词法扫描：跳过空白、注释与引号内的内容，只在括号深度为 0 的位置匹配关键字。
//   - 触发器：先找到事件关键字 UPDATE / INSERT / DELETE，其后的第一个顶层 ON 即目标表
//     （UPDATE OF "on" 这类列名在引号内，不会误判；WHEN 子句与触发器体里的 JOIN … ON
//     位于目标表之后，不在扫描范围内）；
//   - 索引：第一个顶层 ON（其后的 WHERE 子句同样在目标表之后）。
//
// ON 后的表名支持四种引用形式（裸名可含非 ASCII 字符）与 schema.table 前缀（只替换
// 表名部分）。定位到的表名与源表不符、或无法定位时返回 false，由调用方整体回滚。
func rewriteOnTarget(ddl, sourceTable, quotedNew string) (string, bool) {
	s := ddl
	n := len(s)
	depth := 0
	kind := ""         // TRIGGER / INDEX
	seenEvent := false // 触发器：是否已越过事件关键字
	i := 0
	for i < n {
		c := s[i]
		switch {
		case isSQLSpace(c):
			i++
		case c == '-' && i+1 < n && s[i+1] == '-':
			for i < n && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return "", false
			}
			i += j + 4
		case c == '\'', c == '"', c == '`':
			j := scanQuoted(s, i)
			if j < 0 {
				return "", false
			}
			i = j
		case c == '[':
			j := strings.IndexByte(s[i+1:], ']')
			if j < 0 {
				return "", false
			}
			i += j + 2
		case c == '(':
			depth++
			i++
		case c == ')':
			if depth == 0 {
				return "", false
			}
			depth--
			i++
		case depth > 0:
			i++
		case isBareIdentStart(c):
			j := i + 1
			for j < n && isBareIdentPart(s[j]) {
				j++
			}
			switch word := strings.ToUpper(s[i:j]); {
			case kind == "":
				if word == "TRIGGER" || word == "INDEX" {
					kind = word
				}
			case kind == "TRIGGER" && !seenEvent:
				seenEvent = word == "UPDATE" || word == "INSERT" || word == "DELETE"
			default:
				if word == "ON" {
					return replaceOnTarget(s, j, sourceTable, quotedNew)
				}
			}
			i = j
		default:
			i++
		}
	}
	return "", false
}

// replaceOnTarget 解析 ON 之后的表名（可带 schema. 前缀），与源表名一致时替换为新表名。
func replaceOnTarget(s string, pos int, sourceTable, quotedNew string) (string, bool) {
	var start, end int
	var name string
	for i := pos; ; {
		j := skipSpaceAndComments(s, i)
		v, e, ok := scanIdentifier(s, j)
		if !ok {
			return "", false
		}
		start, end, name = j, e, v
		i = skipSpaceAndComments(s, e)
		if i < len(s) && s[i] == '.' {
			i++
			continue
		}
		break
	}
	if !strings.EqualFold(name, sourceTable) {
		return "", false
	}
	return s[:start] + quotedNew + s[end:], true
}

// scanIdentifier 读取 i 处的标识符，返回其真实名字（去掉引用与转义）与结束位置。
func scanIdentifier(s string, i int) (string, int, bool) {
	if i >= len(s) {
		return "", 0, false
	}
	switch c := s[i]; {
	case c == '"' || c == '`':
		end := scanQuoted(s, i)
		if end < 0 {
			return "", 0, false
		}
		inner := s[i+1 : end-1]
		if c == '"' {
			inner = strings.ReplaceAll(inner, `""`, `"`)
		}
		return inner, end, true
	case c == '[':
		j := strings.IndexByte(s[i+1:], ']')
		if j < 0 {
			return "", 0, false
		}
		return s[i+1 : i+1+j], i + j + 2, true
	case isBareIdentStart(c):
		j := i + 1
		for j < len(s) && isBareIdentPart(s[j]) {
			j++
		}
		return s[i:j], j, true
	}
	return "", 0, false
}

// scanQuoted 返回以 i 处引号开头的引号单元的结束位置（不含）；” 与 "" 是转义。
func scanQuoted(s string, i int) int {
	quote := s[i]
	for j := i + 1; j < len(s); j++ {
		if s[j] != quote {
			continue
		}
		if quote != '`' && j+1 < len(s) && s[j+1] == quote {
			j++
			continue
		}
		return j + 1
	}
	return -1
}

// skipSpaceAndComments 返回 i 起第一个空白与注释之后的位置。
func skipSpaceAndComments(s string, i int) int {
	for i < len(s) {
		c := s[i]
		switch {
		case isSQLSpace(c):
			i++
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return len(s)
			}
			i += j + 4
		default:
			return i
		}
	}
	return i
}

// isBareIdentStart / isBareIdentPart 按 SQLite 规则判断裸标识符的字符：
// 首字符为 ASCII 字母、下划线或任意非 ASCII 字符，其余字符另加数字与 $。
func isBareIdentStart(c byte) bool {
	return c >= 0x80 || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isBareIdentPart(c byte) bool {
	return isBareIdentStart(c) || c == '$' || (c >= '0' && c <= '9')
}

func isSQLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// ---------- 预检 ----------

// Preview 汇总源表结构信息（DDL 原文/索引/触发器/行数）。
// 只读校验与目标冲突检测由服务层完成（这里只读源侧）。
func (r *TransferRepository) Preview(ctx context.Context, sourceTable string) (domain.TransferPreview, error) {
	out := domain.TransferPreview{}
	typ, err := r.sourceSch.ObjectType(sourceTable)
	if err != nil {
		return out, err
	}
	if typ != "table" {
		return out, fmt.Errorf("对象 %q 不是表，无法传输", sourceTable)
	}
	out.SourceDDL, err = r.sourceSch.GetObjectSQL(sourceTable)
	if err != nil {
		return out, err
	}
	indexes, err := r.sourceSch.GetTableIndexesFull(sourceTable)
	if err != nil {
		return out, err
	}
	for _, idx := range indexes {
		// origin=c 为手动创建的索引；u/pk 由表约束自动创建，随建表语句走
		if idx.Origin == "c" && strings.TrimSpace(idx.SQL) != "" {
			out.IndexDDLs = append(out.IndexDDLs, idx.SQL)
		}
	}
	triggers, err := r.sourceSch.TableTriggers(sourceTable)
	if err != nil {
		return out, err
	}
	for _, tr := range triggers {
		if strings.TrimSpace(tr.SQL) != "" {
			out.TriggerDDLs = append(out.TriggerDDLs, tr.SQL)
		}
	}
	cols, err := r.sourceSch.GetTableColumns(sourceTable)
	if err != nil {
		return out, err
	}
	out.ColumnCount = len(cols)
	data := NewDataRepository(r.store, r.sourceID)
	if out.RowCount, err = data.CountAll(sourceTable); err != nil {
		return out, err
	}
	return out, nil
}

// ---------- 执行 ----------

// transferBatchSize 每批读取的行数（读一批关一批，内存有界）。
const transferBatchSize = 1000

// TransferProgress 传输进度回调：phase = copy / finalize。
type TransferProgress func(phase string, copied int64)

// TransferOutcome 传输执行结果：复制行数与新表里的外键违例数（见 countFKViolations）。
type TransferOutcome struct {
	Copied       int64
	FKViolations int64
}

// TransferTargetDDL 将在目标库执行的语句（表名已改写为目标表名）。
type TransferTargetDDL struct {
	CreateTable string
	Indexes     []string // 仅 req.IncludeIndexes 时的索引语句
	Triggers    []string // 仅 req.IncludeTriggers 时的触发器语句
}

// TargetDDL 生成将在目标库执行的语句：建表语句换表名（自引用外键的 REFERENCES 一并换），
// 勾选了要连带的索引/触发器把 ON 子句换指向新表名。预览与执行共用，预览展示的就是将要执行的。
func (r *TransferRepository) TargetDDL(req domain.TransferRequest, preview domain.TransferPreview) (TransferTargetDDL, error) {
	out := TransferTargetDDL{}
	createSQL, err := rewriteCreateTableName(preview.SourceDDL, req.TargetTable)
	if err != nil {
		return out, err
	}
	quotedTarget, err := identifier.ValidateAndQuote(req.TargetTable)
	if err != nil {
		return out, fmt.Errorf("目标表名非法: %w", err)
	}
	// 新旧表名不同时，索引/触发器的 ON 子句要改指向新表名
	rewriteOn := func(ddl, what string) (string, error) {
		if req.SourceTable == req.TargetTable {
			return ddl, nil
		}
		rewritten, ok := rewriteOnTarget(ddl, req.SourceTable, quotedTarget)
		if !ok {
			return "", fmt.Errorf("%s DDL 无法改写成新的表名，不支持改名传输: %s", what, ddl)
		}
		return rewritten, nil
	}
	// 自引用外键同理：父表就是这张表，表名变了 REFERENCES 要跟着变
	if req.SourceTable != req.TargetTable {
		rewritten, ok := rewriteSelfReferences(createSQL, req.SourceTable, quotedTarget)
		if !ok {
			return out, fmt.Errorf("建表语句中的自引用外键无法改写成新的表名，不支持改名传输: %s", createSQL)
		}
		createSQL = rewritten
	}
	out.CreateTable = createSQL
	if req.IncludeIndexes {
		for _, ddl := range preview.IndexDDLs {
			rewritten, err := rewriteOn(ddl, "索引")
			if err != nil {
				return TransferTargetDDL{}, err
			}
			out.Indexes = append(out.Indexes, rewritten)
		}
	}
	if req.IncludeTriggers {
		for _, ddl := range preview.TriggerDDLs {
			rewritten, err := rewriteOn(ddl, "触发器")
			if err != nil {
				return TransferTargetDDL{}, err
			}
			out.Triggers = append(out.Triggers, rewritten)
		}
	}
	return out, nil
}

// Apply 执行传输：目标单事务（建表 → 拷数据 → 建索引 → 建触发器），
// 任一步失败整体回滚目标侧；源侧只读不受影响。
// 目标连接的 foreign_keys 由服务层在事务外切换（事务内是 no-op）。
func (r *TransferRepository) Apply(ctx context.Context, req domain.TransferRequest, progress TransferProgress) (TransferOutcome, error) {
	srcDB, err := r.store.DB(r.sourceID)
	if err != nil {
		return TransferOutcome{}, err
	}
	tgtDB, err := r.store.DB(r.targetID)
	if err != nil {
		return TransferOutcome{}, err
	}

	preview, err := r.Preview(ctx, req.SourceTable)
	if err != nil {
		return TransferOutcome{}, err
	}
	target, err := r.TargetDDL(req, preview)
	if err != nil {
		return TransferOutcome{}, err
	}
	createSQL := target.CreateTable

	tx, err := tgtDB.BeginTx(ctx, nil)
	if err != nil {
		return TransferOutcome{}, fmt.Errorf("开启目标事务失败: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, createSQL); err != nil {
		return TransferOutcome{}, fmt.Errorf("创建目标表失败（已回滚）: %w", err)
	}

	var out TransferOutcome
	if req.IncludeData {
		if out.Copied, err = r.copyData(ctx, srcDB, tx, req, preview.RowCount, progress); err != nil {
			return TransferOutcome{}, err
		}
		if out.FKViolations, err = r.countFKViolations(ctx, tx, req.TargetTable); err != nil {
			return TransferOutcome{}, err
		}
	}

	if progress != nil {
		progress("finalize", out.Copied)
	}
	// 索引/触发器按原文重建（ON 子句改写为目标表名；名称冲突时整体回滚）
	for _, ddl := range target.Indexes {
		if _, err := tx.ExecContext(ctx, ddl); err != nil {
			return TransferOutcome{}, fmt.Errorf("创建索引失败（已回滚）: %w", err)
		}
	}
	for _, ddl := range target.Triggers {
		if _, err := tx.ExecContext(ctx, ddl); err != nil {
			return TransferOutcome{}, fmt.Errorf("创建触发器失败（已回滚）: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return TransferOutcome{}, fmt.Errorf("提交目标事务失败: %w", err)
	}
	return out, nil
}

// countFKViolations 在目标事务内清点新表的外键违例（可在事务内运行）。复制期间目标侧
// 关闭了外键约束（自引用表的父行可能晚于子行写入），悬空引用——被引用的表没传、
// 行不全，或源库自带的违例——只有在这里才查得出来。"父表不存在"由预检阻断，
// 这里查到的是数据层面的缺口：不阻断传输，如实上报给用户。
// 没有外键的表 SQLite 直接返回空结果，不需要另行判断。
func (r *TransferRepository) countFKViolations(ctx context.Context, tx *sql.Tx, table string) (int64, error) {
	quoted, err := identifier.ValidateAndQuote(table)
	if err != nil {
		return 0, fmt.Errorf("目标表名非法: %w", err)
	}
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check("+quoted+")")
	if err != nil {
		return 0, fmt.Errorf("外键检查执行失败（已回滚）: %w", err)
	}
	defer rows.Close()
	var n int64
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("外键检查读取失败（已回滚）: %w", err)
	}
	return n, nil
}

// copyData 分批拷贝数据：源侧 SELECT 一批 → 立即扫描到内存 → 关闭结果集 →
// 目标事务内逐行参数绑定 INSERT。rowid 表按 rowid 范围分批（免 OFFSET 扫描）；
// WITHOUT ROWID 表按 OFFSET 分批（此类表通常较小）。
func (r *TransferRepository) copyData(
	ctx context.Context,
	srcDB *sql.DB,
	tx *sql.Tx,
	req domain.TransferRequest,
	total int64,
	progress TransferProgress,
) (int64, error) {
	columns, err := r.sourceSch.InsertableColumns(req.SourceTable)
	if err != nil {
		return 0, err
	}
	if len(columns) == 0 {
		return 0, fmt.Errorf("源表没有可复制的普通列")
	}
	quotedCols := make([]string, 0, len(columns))
	for _, c := range columns {
		q, err := identifier.QuoteExisting(c)
		if err != nil {
			return 0, fmt.Errorf("源列名非法: %w", err)
		}
		quotedCols = append(quotedCols, q)
	}
	colList := strings.Join(quotedCols, ", ")
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
	insertSQL := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		identifier.Quote(req.TargetTable), colList, placeholders)

	// 预编译插入语句：同一 SQL 逐行执行，免每行重解析（同 tabular.Import 引擎）
	insertStmt, err := tx.PrepareContext(ctx, insertSQL)
	if err != nil {
		return 0, fmt.Errorf("准备插入语句失败: %w", err)
	}
	defer insertStmt.Close()

	srcQ, err := identifier.QuoteExisting(req.SourceTable)
	if err != nil {
		return 0, err
	}

	// 读一批 → 写一批；scanRow 立即拷贝 []byte（驱动复用缓冲）
	readBatch := func(where string, args ...any) ([][]any, error) {
		rows, err := srcDB.QueryContext(ctx,
			fmt.Sprintf("SELECT %s FROM %s%s", colList, srcQ, where), args...)
		if err != nil {
			return nil, fmt.Errorf("读取源数据失败: %w", err)
		}
		var batch [][]any
		for rows.Next() {
			values := make([]any, len(columns))
			ptrs := make([]any, len(columns))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, fmt.Errorf("读取源数据行失败: %w", err)
			}
			row := make([]any, len(values))
			for i, v := range values {
				if b, ok := v.([]byte); ok {
					row[i] = append([]byte(nil), b...) // 拷贝，防驱动复用缓冲
				} else {
					row[i] = v
				}
			}
			batch = append(batch, row)
			if len(batch) >= transferBatchSize {
				break
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("读取源数据失败: %w", err)
		}
		rows.Close()
		return batch, nil
	}
	insertBatch := func(batch [][]any) (int64, error) {
		var n int64
		for _, row := range batch {
			if _, err := insertStmt.ExecContext(ctx, row...); err != nil {
				return n, fmt.Errorf("写入目标数据失败（已回滚）: %w", err)
			}
			n++
		}
		return n, nil
	}

	var copied int64
	if r.sourceSch.HasRowidColumn(req.SourceTable) {
		// rowid 范围分批：边界探测（同表重建的分块技术，免 OFFSET）
		var prev *int64
		for {
			if err := ctx.Err(); err != nil {
				return copied, fmt.Errorf("传输已取消（已回滚）: %w", err)
			}
			boundQuery := fmt.Sprintf("SELECT rowid FROM %s", srcQ)
			var boundArgs []any
			if prev != nil {
				boundQuery += " WHERE rowid > ?"
				boundArgs = append(boundArgs, *prev)
			}
			boundQuery += fmt.Sprintf(" ORDER BY rowid LIMIT 1 OFFSET %d", transferBatchSize-1)
			var upper int64
			err := srcDB.QueryRowContext(ctx, boundQuery, boundArgs...).Scan(&upper)
			hasBound := true
			if errors.Is(err, sql.ErrNoRows) {
				hasBound = false
			} else if err != nil {
				return copied, fmt.Errorf("探测分批边界失败: %w", err)
			}

			var where string
			var args []any
			switch {
			case prev != nil && hasBound:
				where, args = " WHERE rowid > ? AND rowid <= ?", []any{*prev, upper}
			case prev != nil:
				where, args = " WHERE rowid > ?", []any{*prev}
			case hasBound:
				where, args = " WHERE rowid <= ?", []any{upper}
			}
			batch, err := readBatch(where, args...)
			if err != nil {
				return copied, err
			}
			if len(batch) == 0 {
				return copied, nil
			}
			n, err := insertBatch(batch)
			copied += n
			if progress != nil {
				progress("copy", copied)
			}
			if err != nil {
				return copied, err
			}
			if !hasBound || int64(len(batch)) < transferBatchSize {
				return copied, nil
			}
			prev = &upper
		}
	}

	// WITHOUT ROWID：按 OFFSET 分批
	offset := 0
	for {
		if err := ctx.Err(); err != nil {
			return copied, fmt.Errorf("传输已取消（已回滚）: %w", err)
		}
		batch, err := readBatch(fmt.Sprintf(" LIMIT %d OFFSET %d", transferBatchSize, offset), nil...)
		if err != nil {
			return copied, err
		}
		if len(batch) == 0 {
			return copied, nil
		}
		n, err := insertBatch(batch)
		copied += n
		if progress != nil {
			progress("copy", copied)
		}
		if err != nil {
			return copied, err
		}
		if int64(len(batch)) < transferBatchSize {
			return copied, nil
		}
		offset += transferBatchSize
	}
}
