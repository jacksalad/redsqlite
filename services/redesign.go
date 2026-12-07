package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/identifier"
	"github.com/redjack/redsqlite/internal/schemadsl"
	"github.com/redjack/redsqlite/repository"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// 表重建（V2.4）：改类型/约束/列序/主键/表名/新增外键。
// 流程：建临时新表 → 拷数据 → 删旧表 → 改名 → 重建索引/触发器，
// 全程单事务，提交前 PRAGMA foreign_key_check 校验，任一步失败整体回滚。
// 外键约束在事务外切换（事务内是 no-op）；单连接保证无并发窗口。

const redesignTempPrefix = "__rs_tmp_"

// RedesignProgressEvent 表重建进度事件名（V3.0）；data 为
// {connId, table, phase, copied, total}，phase: copy=拷贝数据 / finalize=重建索引触发器。
const RedesignProgressEvent = "redesign:progress"

// PreviewTableRedesign 预览表重建：依序语句、提示与阻断原因。
func (s *SchemaService) PreviewTableRedesign(connID string, rd domain.TableRedesign) (domain.RedesignPreview, error) {
	preview, _, err := s.bind(connID).buildRedesign(rd)
	return preview, err
}

// ApplyTableRedesign 执行表重建（重新校验后执行）。数据拷贝按 rowid
// 分块（V3.0），块间通过 RedesignProgressEvent 事件回报进度；
// WITHOUT ROWID 表无法分块，仅发一次总进度。任一步失败整体回滚。
// 重建同时登记到 taskreg（体验优化 2）：全局任务界面能看到进度并中止，中止即回滚。
func (s *SchemaService) ApplyTableRedesign(connID string, rd domain.TableRedesign) error {
	b := s.bind(connID)
	preview, plan, err := b.buildRedesign(rd)
	if err != nil {
		return err
	}
	if preview.Blocked != "" {
		return fmt.Errorf("%s", preview.Blocked)
	}

	// 记录初始外键开关，结束时恢复
	fkWasOn := b.schema.ForeignKeysEnabled()
	if err := b.schema.SetForeignKeys(false); err != nil {
		return err
	}
	defer func() {
		if err := b.schema.SetForeignKeys(fkWasOn); err != nil {
			slog.Error("恢复外键约束开关失败", "connID", connID, "err", err)
		}
	}()

	base, err := b.store.Context(connID)
	if err != nil {
		return err
	}
	task, ctx := s.tasks.Start("redesign", connID, "重新设计表 "+rd.Table, base)
	defer task.Done()

	total := int64(0)
	if plan.Copy != nil {
		total = plan.Copy.Total
	}
	lastProgress := int64(0)
	chunk := redesignChunkSize(total)
	emit := func(phase string, copied int64) {
		task.SetProgress(copied, total, phase)
		app := application.Get()
		if app == nil {
			return // 单元测试环境无应用实例
		}
		app.Event.Emit(RedesignProgressEvent, map[string]any{
			"connId": connID, "table": rd.Table,
			"phase": phase, "copied": copied, "total": total,
		})
	}
	if err := b.schema.ExecRedesignPlan(ctx, plan, chunk, func(copied int64) {
		lastProgress = copied
		emit("copy", copied)
	}); err != nil {
		if errors.Is(err, context.Canceled) {
			slog.Info("表重建已取消并回滚", "connID", connID, "table", rd.Table)
			return fmt.Errorf("表重建已取消，表结构未改动")
		}
		slog.Error("表重建失败", "connID", connID, "table", rd.Table, "err", err)
		return err
	}
	// 数据拷贝完成后进入索引/触发器重建阶段（不可分块，提示前端）
	if plan.Copy != nil && lastProgress > 0 {
		emit("finalize", lastProgress)
	}
	slog.Info("表重建完成", "connID", connID, "table", rd.Table, "newTable", rd.NewTable, "steps", len(preview.SQL))
	return nil
}

// redesignChunkSize 按预计行数自适应分块：约 200 次进度回调封顶，
// 小表一次整拷（1000 行以下一个块）。边界钳制在 repository 侧。
func redesignChunkSize(total int64) int {
	if total <= 0 {
		return 2000
	}
	size := total / 200
	if size < redesignMinChunkHint {
		size = redesignMinChunkHint
	}
	return int(size)
}

const redesignMinChunkHint = 1000

// buildRedesign 校验并生成重建语句序列与执行计划（预览与执行共用）。
func (b *boundSchema) buildRedesign(rd domain.TableRedesign) (domain.RedesignPreview, repository.RedesignPlan, error) {
	plan := repository.RedesignPlan{}
	blocked := func(msg string) (domain.RedesignPreview, repository.RedesignPlan, error) {
		return domain.RedesignPreview{Blocked: msg}, plan, nil
	}
	if b.store.ReadOnly(b.connID) {
		return blocked("数据库以只读方式打开，无法修改结构")
	}
	typ, err := b.schema.ObjectType(rd.Table)
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	if typ != "table" {
		return blocked(fmt.Sprintf("对象 %q 不是表，无法重设计", rd.Table))
	}
	// 虚拟表（FTS/R-Tree 等）的结构由虚拟表模块定义：有的没有隐藏列、躲得过"生成列"
	// 检查，会被当成普通表重建成空壳；影子表由虚拟表模块维护，单独改结构会破坏虚拟表
	meta, err := b.schema.GetTableMeta(rd.Table)
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	switch meta.Kind {
	case "virtual":
		return blocked(fmt.Sprintf("%q 是虚拟表，结构由虚拟表模块定义，无法重设计", rd.Table))
	case "shadow":
		return blocked(fmt.Sprintf("%q 是虚拟表的影子表，由虚拟表模块维护，不能单独修改结构", rd.Table))
	}

	// ---------- 收集现状 ----------
	ddl, err := b.schema.GetObjectSQL(rd.Table)
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	cols, err := b.schema.GetTableColumns(rd.Table)
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	fks, err := b.schema.GetTableForeignKeys(rd.Table)
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	indexes, err := b.schema.GetTableIndexesFull(rd.Table)
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	triggers, err := b.schema.TableTriggers(rd.Table)
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	allSchema, err := b.schema.GetSchema()
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	// 依赖视图（直接或经其他视图间接引用本表）：DROP TABLE 后它们悬空，RENAME 阶段
	// SQLite 重解析全库视图会因此失败 → 必须先删，RENAME 后按依赖序按原文重建
	depViews := dependentViews(allSchema.Views, rd.Table)
	// 其他表上引用了本表的触发器：RENAME 阶段 SQLite 会重解析全库触发器，
	// 这些触发器在"DROP 旧表 → RENAME 回原名"窗口内悬空 → 必须一并先删后建。
	// 挂在依赖视图上的触发器（DROP VIEW 会连带删除）与引用了依赖视图的触发器同理
	depViewNames := make(map[string]bool, len(depViews))
	for _, v := range depViews {
		depViewNames[v.Name] = true
	}
	var refTriggers []domain.TriggerInfo
	for _, tr := range allSchema.Triggers {
		if tr.Table == rd.Table {
			continue
		}
		if repository.ContainsIdentifier(tr.SQL, rd.Table) || depViewNames[tr.Table] ||
			mentionsAnyView(tr.SQL, depViews) {
			refTriggers = append(refTriggers, tr)
		}
	}
	hasGenerated, err := b.schema.HasGeneratedColumns(rd.Table)
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	withoutRowid := !b.schema.HasRowidColumn(rd.Table)

	// ---------- 保守阻断 ----------
	if hasGenerated {
		return blocked("表含生成列（表达式仅存于建表语句中），暂不支持重建")
	}
	upperDDL := strings.ToUpper(ddl)
	if repositoryContainsWord(upperDDL, "CHECK") {
		return blocked(fmt.Sprintf("建表语句包含 %s 约束（无法从系统表还原），暂不支持重建", "CHECK"))
	}
	// 列级 COLLATE 是列的固有属性（决定该列所有比较与排序），系统表里没有记录、
	// 重建必然丢失；表级 UNIQUE (...) 内的 COLLATE 只作用于该唯一约束，
	// 可由索引元数据还原（见"重建索引"），不在此阻断
	if collateOutsideTableUnique(ddl) {
		return blocked(fmt.Sprintf("建表语句包含 %s 约束（无法从系统表还原），暂不支持重建", "COLLATE"))
	}
	// 约束上的 ON CONFLICT 冲突解决方式与外键上的 DEFERRABLE 同样不在任何系统表里：
	// 重建后插入冲突时本该 REPLACE 的变成报错，本该延迟到提交才检查的外键变成立即检查
	if clause := unrecoverableConstraint(ddl); clause != "" {
		msg := fmt.Sprintf("建表语句包含 %s 子句（无法从系统表还原），暂不支持重建", clause)
		if clause == "ON CONFLICT" {
			msg += "；ON CONFLICT ABORT 是默认行为，可删掉该子句后再重建"
		}
		return blocked(msg)
	}

	// ---------- 列清单校验与映射 ----------
	existing := map[string]bool{}
	for _, c := range cols {
		existing[c.Name] = true
	}
	seenOld := map[string]bool{}
	finalNames := map[string]bool{}
	renamed := map[string]string{} // 旧名 -> 新名
	dropped := map[string]bool{}
	newCols := 0
	for _, rc := range rd.Columns {
		if rc.Name != "" {
			if !existing[rc.Name] {
				return blocked(fmt.Sprintf("列 %q 不存在于表中", rc.Name))
			}
			if seenOld[rc.Name] {
				return blocked(fmt.Sprintf("列 %q 在清单中重复出现", rc.Name))
			}
			seenOld[rc.Name] = true
		} else {
			if strings.TrimSpace(rc.NewName) == "" {
				return blocked("新增列必须填写新列名")
			}
			newCols++
		}
		final := rc.NewName
		if final == "" {
			final = rc.Name
		}
		if finalNames[final] {
			return blocked(fmt.Sprintf("新列名 %q 重复", final))
		}
		finalNames[final] = true
		if rc.Drop {
			if rc.Name == "" {
				return blocked("新增列不能标记删除")
			}
			dropped[rc.Name] = true
		} else if rc.Name != "" && rc.NewName != "" && rc.NewName != rc.Name {
			renamed[rc.Name] = rc.NewName
		}
	}
	var missing []string
	for _, c := range cols {
		if !seenOld[c.Name] {
			missing = append(missing, c.Name)
		}
	}
	if len(missing) > 0 {
		return blocked("列清单必须覆盖全部现有字段，缺少：" + strings.Join(missing, "、"))
	}
	surviveCount := len(cols) - len(dropped) + newCols
	if surviveCount == 0 {
		return blocked("表至少要保留一个字段")
	}
	anyColumnChange := len(renamed) > 0 || len(dropped) > 0

	// 依赖视图只能按原文重建：引用了被改名/删除的列就无法恢复 → 预览期阻断
	for _, v := range depViews {
		for old := range renamed {
			if repository.ContainsIdentifier(v.SQL, old) {
				return blocked(fmt.Sprintf("视图 %q 引用了改名的列 %q，请先删除该视图", v.Name, old))
			}
		}
		for old := range dropped {
			if repository.ContainsIdentifier(v.SQL, old) {
				return blocked(fmt.Sprintf("视图 %q 引用了被删除的列 %q，请先删除该视图", v.Name, old))
			}
		}
	}

	// 新表名
	finalTable := strings.TrimSpace(rd.NewTable)
	if finalTable == "" {
		finalTable = rd.Table
	}
	if finalTable != rd.Table {
		exists, err := b.schema.NameExists(finalTable)
		if err != nil {
			return domain.RedesignPreview{}, plan, err
		}
		if exists {
			return blocked(fmt.Sprintf("已存在同名对象 %q", finalTable))
		}
		if len(triggers) > 0 {
			return blocked("表上存在触发器时不支持同时重命名表（请先删除触发器或去掉重命名）")
		}
		// 其他表的外键引用不会被重写，重建后的外键检查必然失败 → 直接阻断
		if refs, err := b.schema.ForeignKeysReferencing(rd.Table, ""); err == nil && len(refs) > 0 {
			return blocked("其他表通过外键引用该表（" + fkRefSummary(refs) + "），不支持重命名")
		}
		// 任意触发器引用旧表名：重命名后按原文重建必然失败；视图悬空会破坏后续
		// 其他 ALTER RENAME 的重解析 → 一并阻断（此处 allSchema 已在上面加载）
		var triggerRefs, viewRefs []string
		for _, tr := range allSchema.Triggers {
			if repository.ContainsIdentifier(tr.SQL, rd.Table) {
				triggerRefs = append(triggerRefs, tr.Name)
			}
		}
		for _, v := range allSchema.Views {
			if repository.ContainsIdentifier(v.SQL, rd.Table) {
				viewRefs = append(viewRefs, v.Name)
			}
		}
		if len(triggerRefs) > 0 || len(viewRefs) > 0 {
			parts := append(triggerRefs, viewRefs...)
			return blocked("以下触发器/视图引用了该表，重命名将使其失效（请先调整）：" + strings.Join(parts, "、"))
		}
		// 部分索引/表达式索引只能按原文重建（ON 子句仍指向旧表名），改名后
		// 旧表名不复存在、CREATE INDEX 必然失败 → 预览期直接阻断而不是执行中途回滚
		for _, idx := range indexes {
			if idx.Origin == "c" && (idx.Partial || idx.HasExpression) {
				return blocked(fmt.Sprintf(
					"索引 %q 是部分索引/表达式索引，重建时按原文指向旧表名，不支持同时重命名表（请先删除该索引或去掉重命名）", idx.Name))
			}
		}
	}

	// 主键：新设计中的主键列
	var pkCols []domain.RedesignColumn
	for _, rc := range rd.Columns {
		if rc.PrimaryKey && !rc.Drop {
			pkCols = append(pkCols, rc)
		}
	}
	if withoutRowid && len(pkCols) == 0 {
		return blocked("WITHOUT ROWID 表必须保留主键")
	}
	hadAutoincrement := repositoryContainsWord(upperDDL, "AUTOINCREMENT")
	keepAutoincrement := hadAutoincrement && len(pkCols) == 1 &&
		strings.EqualFold(strings.TrimSpace(pkCols[0].Type), "INTEGER")

	// ---------- 生成新表 CREATE ----------
	specCols := make([]domain.ColumnSpec, 0, surviveCount)
	for _, rc := range rd.Columns {
		if rc.Drop {
			continue
		}
		name := rc.NewName
		if name == "" {
			name = rc.Name
		}
		if rc.Name == "" && rc.NotNull {
			// 新增 NOT NULL 列必须有非 NULL 默认值（拷贝阶段靠默认值填充）
			d := strings.TrimSpace(rc.Default)
			if d == "" || (!rc.DefaultIsExpression && strings.EqualFold(d, "NULL")) {
				return blocked(fmt.Sprintf("新增的 NOT NULL 列 %q 必须提供非 NULL 默认值", name))
			}
		}
		specCols = append(specCols, domain.ColumnSpec{
			Name:                name,
			Type:                rc.Type,
			NotNull:             rc.NotNull,
			PrimaryKey:          rc.PrimaryKey,
			AutoIncrement:       rc.PrimaryKey && keepAutoincrement,
			Default:             rc.Default,
			DefaultIsExpression: rc.DefaultIsExpression,
		})
	}

	// 外键：现有（单列映射改名；复合按原文重建，V3.0）+ 新增
	fkSpecs := make([]domain.ForeignKeySpec, 0, len(fks))
	fkByID := map[int][]domain.ForeignKeyInfo{}
	for _, fk := range fks {
		fkByID[fk.ID] = append(fkByID[fk.ID], fk)
	}
	// 声明删除的现有外键（体验优化 8）：编号来自 foreign_key_list，表结构变了可能对不上，先核对
	for _, id := range rd.DropForeignKeyIDs {
		if len(fkByID[id]) == 0 {
			return blocked(fmt.Sprintf("要删除的外键（编号 %d）不存在，请刷新结构后重试", id))
		}
	}
	var removedFKs []string
	for id := 0; id <= maxFKID(fkByID); id++ {
		group := fkByID[id]
		if len(group) == 0 {
			continue
		}
		if slices.Contains(rd.DropForeignKeyIDs, id) {
			removedFKs = append(removedFKs, describeForeignKey(group))
			continue
		}
		onDelete := group[0].OnDelete
		if onDelete == "" || strings.EqualFold(onDelete, "NO ACTION") {
			onDelete = ""
		}
		onUpdate := group[0].OnUpdate
		if onUpdate == "" || strings.EqualFold(onUpdate, "NO ACTION") {
			onUpdate = ""
		}
		if len(group) > 1 {
			// 复合外键（V3.0）：按 (id, seq) 聚合的列序重建表级 FOREIGN KEY；
			// 涉及删除/改名列仍阻断（复合列映射无法从系统表可靠还原）
			sort.Slice(group, func(i, j int) bool { return group[i].Seq < group[j].Seq })
			cols := make([]string, 0, len(group))
			refCols := make([]string, 0, len(group))
			for _, fk := range group {
				if dropped[fk.Column] {
					return blocked(fmt.Sprintf("复合外键（引用 %q）的列 %q 不能删除，请先通过 SQL 移除该外键", fk.RefTable, fk.Column))
				}
				if _, isRenamed := renamed[fk.Column]; isRenamed {
					return blocked(fmt.Sprintf("复合外键（引用 %q）涉及改名列 %q，暂不支持（请先通过 SQL 处理）", fk.RefTable, fk.Column))
				}
				cols = append(cols, fk.Column)
				refCols = append(refCols, fk.RefColumn)
			}
			// RefColumns 任一为空 → 引用父表主键，省略被引用列清单
			for _, rc := range refCols {
				if rc == "" {
					refCols = nil
					break
				}
			}
			fkSpecs = append(fkSpecs, domain.ForeignKeySpec{
				RefTable: group[0].RefTable, OnDelete: onDelete, OnUpdate: onUpdate,
				Columns: cols, RefColumns: refCols,
			})
			continue
		}
		fk := group[0]
		if dropped[fk.Column] {
			return blocked(fmt.Sprintf("外键列 %q 不能删除", fk.Column))
		}
		mapped := fk.Column
		if n, ok := renamed[fk.Column]; ok {
			mapped = n
		}
		fkSpecs = append(fkSpecs, domain.ForeignKeySpec{
			Column: mapped, RefTable: fk.RefTable, RefColumn: fk.RefColumn,
			OnDelete: onDelete, OnUpdate: onUpdate,
		})
	}
	for _, fk := range rd.AddForeignKeys {
		if !finalNames[fk.Column] {
			return blocked(fmt.Sprintf("新增外键的列 %q 不在新表字段中", fk.Column))
		}
		fkSpecs = append(fkSpecs, fk)
	}

	// 被其他表的外键引用的列不能改名/删除，隐式引用主键的外键要求主键不变——否则引用方
	// 失配，只能等提交前的外键检查报出 SQLite 原始的 foreign key mismatch
	referencing, err := b.schema.ForeignKeysReferencing(rd.Table, "")
	if err != nil {
		return domain.RedesignPreview{}, plan, err
	}
	for _, ref := range referencing {
		if ref.ToCol == "" {
			// 引用父表主键（未写明被引用列）：主键变了，引用就指向别的列或失配
			if len(pkCols) == 0 || pkChanged(cols, rd) {
				return blocked(fmt.Sprintf("表 %q 的外键引用了本表主键，重设计不能改变主键（请先在 SQL 页处理该外键）", ref.FromTable))
			}
			continue
		}
		if _, isRenamed := renamed[ref.ToCol]; isRenamed || dropped[ref.ToCol] {
			return blocked(fmt.Sprintf("列 %q 被表 %q 的外键引用，不能改名或删除（请先在 SQL 页处理该外键）", ref.ToCol, ref.FromTable))
		}
	}

	// 提交前的外键校验范围：PRAGMA foreign_key_check(表) 只查该表上定义的外键，不查"别的表
	// 引用我"的一侧，所以范围 = 重建表自身 + 引用了它的表。库里别处早已存在的违例（关闭
	// 外键开关期间写入的历史数据）与本次重建无关，不再阻断重建，也免去大库的全库扫描
	plan.CheckTables = []string{finalTable}
	for _, ref := range referencing {
		// 自引用的外键随重建表一并覆盖，无需单列
		if ref.FromTable != rd.Table && !slices.Contains(plan.CheckTables, ref.FromTable) {
			plan.CheckTables = append(plan.CheckTables, ref.FromTable)
		}
	}

	// 临时表名由已有表名派生（碰撞时加后缀）：已有表名可能含白名单以外的字符或多字节
	// 字符，替换成 _ 并按字符边界截断——临时表名是新建的名字，仍要过白名单
	tempBase := identifier.Clip(redesignTempPrefix+identifier.Sanitize(rd.Table), 90)
	tempName := tempBase
	for i := 2; ; i++ {
		exists, err := b.schema.NameExists(tempName)
		if err != nil {
			return domain.RedesignPreview{}, plan, err
		}
		if !exists {
			break
		}
		tempName = fmt.Sprintf("%s_%d", tempBase, i)
	}

	// STRICT 表必须重建成 STRICT（否则被悄悄放宽成普通表）；非法列类型由 schemadsl 拒绝
	createSpec := domain.CreateTableSpec{
		Table: tempName, Columns: specCols, ForeignKeys: fkSpecs, WithoutRowid: withoutRowid,
	}
	// 保留下来的列名是已有的名字（可能含白名单以外的字符），只要求能安全引用；
	// 新列名与改名后的列名仍走白名单
	createSQL, err := schemadsl.BuildCreateTableRebuild(createSpec, meta.Strict, existing)
	if err != nil {
		return blocked(err.Error())
	}

	// ---------- 拷数据 ----------
	var insertCols, selectCols []string
	for _, rc := range rd.Columns {
		if rc.Drop || rc.Name == "" {
			continue
		}
		qNew, err1 := quoteRedesignColumn(rc)
		qOld, err2 := identifier.QuoteExisting(rc.Name)
		if err1 != nil || err2 != nil {
			return blocked("列名非法")
		}
		insertCols = append(insertCols, qNew)
		selectCols = append(selectCols, qOld)
	}
	// rowid 表的隐式 rowid 原样保留：不显式拷贝的话 SQLite 会按拷贝顺序重新编号，
	// 而这类表正是靠 rowid 定位行（不变量 4），外部按 rowid 记下的引用会全部错位。
	// 新设计带 INTEGER PRIMARY KEY（rowid 别名）时 rowid 由该列的值决定，无从保留；
	// 列名占用了 rowid/_rowid_/oid 时这些名字指向的是普通列，也不能拿来拷贝
	keepRowid := !withoutRowid && !hasRowidName(cols, finalNames)
	if keepRowid && len(insertCols) > 0 && len(pkCols) == 1 &&
		strings.EqualFold(strings.TrimSpace(pkCols[0].Type), "INTEGER") {
		keepRowid = false
	}
	if keepRowid {
		insertCols = append([]string{"rowid"}, insertCols...)
		selectCols = append([]string{"rowid"}, selectCols...)
	}
	if len(insertCols) == 0 {
		// 全部旧列都删除、只剩新增列：删列不删行，原表 N 行新表就是 N 行默认值
		// （显式列出 rowid，其余列由 INSERT 取默认值）。没有 rowid 可列就生成不了这些行，
		// 旧做法 INSERT … DEFAULT VALUES 不管原表多少行都只留下一行
		reason := "新增列占用了 rowid/_rowid_/oid 名字"
		if withoutRowid {
			reason = "WITHOUT ROWID 表没有 rowid"
		}
		return blocked("删除全部旧列后无法为新增列逐行生成默认值（" + reason + "），请至少保留一个旧列")
	}
	tableQ, err := identifier.QuoteExisting(rd.Table)
	if err != nil {
		return blocked("表名非法")
	}
	tempQ, err := identifier.ValidateAndQuote(tempName)
	if err != nil {
		return blocked("临时表名非法")
	}

	copySQL := fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s",
		tempQ, strings.Join(insertCols, ", "), strings.Join(selectCols, ", "), tableQ)

	// 执行计划（V3.0）：拷数据独立成步骤，rowid 表按块执行并回报进度
	plan.Pre = []string{createSQL}
	plan.Copy = &repository.RedesignCopyStep{
		Target:     tempQ,
		TargetCols: insertCols,
		Source:     tableQ,
		SourceCols: selectCols,
		ByRowid:    !withoutRowid,
	}
	plan.Copy.Total, _ = b.data.CountAll(rd.Table)

	quoteFinalTable := identifier.QuoteExisting // 未改名：已有名字
	if finalTable != rd.Table {
		quoteFinalTable = identifier.ValidateAndQuote // 改名：新建的名字
	}
	finalQ, err := quoteFinalTable(finalTable)
	if err != nil {
		return blocked("目标表名非法")
	}

	// 官方 12 步流程：先删本表触发器再删表——否则 RENAME 阶段 SQLite
	// 重解析全部触发器时会因悬空引用失败（引用本表的其他表触发器同理）
	statements := []string{createSQL, copySQL}
	droppedTriggerNames := map[string]bool{}
	for _, tr := range append(append([]domain.TriggerInfo{}, triggers...), refTriggers...) {
		if droppedTriggerNames[tr.Name] {
			continue
		}
		droppedTriggerNames[tr.Name] = true
		statements = append(statements, "DROP TRIGGER "+identifier.Quote(tr.Name))
	}
	// 依赖视图逆依赖序删除（依赖者先删，删被依赖者时它上面没有悬空对象）
	for i := len(depViews) - 1; i >= 0; i-- {
		statements = append(statements, "DROP VIEW "+identifier.Quote(depViews[i].Name))
	}
	statements = append(statements,
		fmt.Sprintf("DROP TABLE %s", tableQ),
		fmt.Sprintf("ALTER TABLE %s RENAME TO %s", tempQ, finalQ),
	)
	// RENAME 之后先恢复视图（被依赖者在前），索引与触发器在其后重建
	for _, v := range depViews {
		statements = append(statements, v.SQL)
	}

	// ---------- 重建索引 ----------
	// 表未改名且没有列改名/删除时，索引按原文重建（逐字保留全部选项）；否则按映射后的
	// 列重生成——每列的 COLLATE / DESC 来自 PRAGMA index_xinfo，必须一并还原，
	// 否则 a COLLATE NOCASE 的索引重建后不再命中大小写不敏感比较
	tableRenamed := finalTable != rd.Table
	var warnings []string
	var rebuiltIndexes []domain.RedesignObject
	usedNames := map[string]bool{finalTable: true}
	addIndex := func(name, sqlText, note string) {
		statements = append(statements, sqlText)
		rebuiltIndexes = append(rebuiltIndexes, domain.RedesignObject{Name: name, SQL: sqlText, Note: note})
	}
	for _, idx := range indexes {
		if idx.Origin == "pk" {
			// rowid 表的非 INTEGER 主键由 PRIMARY KEY 子句隐式建索引（WITHOUT ROWID 没有独立索引）。
			// 主键列的 DESC 无法经建表规格表达，丢失会改变索引扫描方向 → 保守阻断
			// （主键列的 COLLATE 已在前面按建表语句阻断）
			if slices.Contains(idx.ColDescs, true) {
				return blocked(fmt.Sprintf("主键 %q 带降序（DESC）选项，暂不支持重建", idx.Name))
			}
			continue
		}
		if idx.Origin == "c" {
			if idx.Partial || idx.HasExpression {
				if anyColumnChange {
					return blocked(fmt.Sprintf(
						"索引 %q 是部分索引/表达式索引，且本次涉及列改名或删除，无法自动重建（请先删除该索引或去掉相关改动）", idx.Name))
				}
				statements = append(statements, idx.SQL) // 原文重建
				rebuiltIndexes = append(rebuiltIndexes, domain.RedesignObject{Name: idx.Name, SQL: idx.SQL})
				continue
			}
			// 普通索引：列与表都没改名时同样按原文重建，否则重生成（支持改名）
			if !anyColumnChange && !tableRenamed {
				addIndex(idx.Name, idx.SQL, "")
				continue
			}
			colList, ok := indexColumnList(idx, renamed, finalNames)
			if !ok {
				warnings = append(warnings, fmt.Sprintf("索引 %q 引用了被删除的列，将不再保留", idx.Name))
				continue
			}
			unique := ""
			if idx.Unique {
				unique = "UNIQUE "
			}
			addIndex(idx.Name, fmt.Sprintf("CREATE %sINDEX %s ON %s (%s)",
				unique, identifier.Quote(idx.Name), finalQ, colList),
				"表或列改名，按新名字重新生成")
			continue
		}
		if idx.Origin == "u" {
			if idx.Partial {
				return blocked(fmt.Sprintf("唯一约束 %q 带部分索引 WHERE 子句，无法自动还原，暂不支持重建", idx.Name))
			}
			// 唯一约束 → 重生成为命名唯一索引（列的 COLLATE 一并带到索引上）
			colList, ok := indexColumnList(idx, renamed, finalNames)
			if !ok {
				return blocked(fmt.Sprintf("唯一约束 %q 覆盖的列被删除，如需删除请先在 SQL 页手动处理", idx.Name))
			}
			mappedCols := make([]string, 0, len(idx.Cols))
			for _, c := range idx.Cols {
				mappedCols = append(mappedCols, nameOr(renamed[c], c))
			}
			name := uniqueIndexName(finalTable, mappedCols)
			for i := 2; ; i++ {
				exists, err := b.schema.NameExists(name)
				if err != nil {
					return domain.RedesignPreview{}, plan, err
				}
				if !exists && !usedNames[name] {
					break
				}
				name = fmt.Sprintf("%s_%d", uniqueIndexName(finalTable, mappedCols), i)
			}
			usedNames[name] = true
			addIndex(name, fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (%s)",
				identifier.Quote(name), finalQ, colList),
				fmt.Sprintf("由 UNIQUE 约束重建为唯一索引（原约束索引名为 %s）", idx.Name))
			warnings = append(warnings, fmt.Sprintf("唯一约束将重建为唯一索引 %s", name))
		}
	}

	// ---------- 重建触发器（本表 + 引用本表的） ----------
	var rebuiltTriggers []domain.RedesignObject
	for _, tr := range append(append([]domain.TriggerInfo{}, triggers...), refTriggers...) {
		if !droppedTriggerNames[tr.Name] {
			continue
		}
		for old := range renamed {
			if repository.ContainsIdentifier(tr.SQL, old) {
				return blocked(fmt.Sprintf("触发器 %q 引用了改名的列 %q，请先删除该触发器", tr.Name, old))
			}
		}
		for old := range dropped {
			if repository.ContainsIdentifier(tr.SQL, old) {
				return blocked(fmt.Sprintf("触发器 %q 引用了删除的列 %q，请先删除该触发器", tr.Name, old))
			}
		}
		if strings.TrimSpace(tr.SQL) != "" {
			statements = append(statements, tr.SQL)
			note := ""
			if tr.Table != rd.Table {
				note = "定义在表 " + tr.Table + " 上（引用了本表，重建期间必须一并先删后建）"
			}
			rebuiltTriggers = append(rebuiltTriggers, domain.RedesignObject{Name: tr.Name, SQL: tr.SQL, Note: note})
		}
	}

	// ---------- 提示 ----------
	if plan.Copy != nil && plan.Copy.Total > 0 {
		warnings = append(warnings, fmt.Sprintf("将复制全部 %d 行数据，大表可能耗时较长（期间数据库保持一致）", plan.Copy.Total))
	}
	if hadAutoincrement {
		warnings = append(warnings, "AUTOINCREMENT 自增计数将重置（从当前最大值重新计）")
	}
	if len(depViews) > 0 {
		names := make([]string, 0, len(depViews))
		for _, v := range depViews {
			names = append(names, v.Name)
		}
		warnings = append(warnings, "以下视图依赖本表，将先删除并在重建后按原文恢复："+strings.Join(names, "、"))
	}
	if len(pkCols) > 0 && pkChanged(cols, rd) {
		warnings = append(warnings, "主键变更后如存在重复值或 NULL，重建将失败并整体回滚")
	}
	if notNullTightened(cols, rd) {
		warnings = append(warnings, "收紧 NOT NULL 后如现有数据含 NULL，重建将失败并整体回滚")
	}
	if typeChanged(cols, rd) {
		warnings = append(warnings, "类型变更将按新类型亲和性转换现有数据（可能丢失精度）")
	}
	for old := range dropped {
		if refs, err := b.schema.ObjectsReferencing(old); err == nil && len(refs) > 0 {
			warnings = append(warnings, fmt.Sprintf("删除列 %s 后以下视图/触发器可能失效：%s", old, strings.Join(refs, "、")))
		}
	}

	// 执行计划的 Post = 建表/拷数据之后的所有语句（statements 前 2 条
	// 是 createSQL 与 copySQL，已进 Pre/Copy）
	plan.Post = statements[2:]
	if plan.Copy != nil && plan.Copy.Total > 100000 {
		warnings = append(warnings, fmt.Sprintf(
			"将分块复制约 %d 行数据并实时回报进度（期间数据库保持一致）", plan.Copy.Total))
	}

	return domain.RedesignPreview{
		SQL: statements, Warnings: warnings,
		Indexes: rebuiltIndexes, Triggers: rebuiltTriggers, RemovedForeignKeys: removedFKs,
	}, plan, nil
}

// describeForeignKey 把一组（同一个 id 的）外键列写成一行可读的定义，用于预览里说明被删除的外键。
func describeForeignKey(group []domain.ForeignKeyInfo) string {
	sorted := append([]domain.ForeignKeyInfo(nil), group...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Seq < sorted[j].Seq })
	cols := make([]string, 0, len(sorted))
	refCols := make([]string, 0, len(sorted))
	for _, fk := range sorted {
		cols = append(cols, fk.Column)
		refCols = append(refCols, fk.RefColumn)
	}
	text := fmt.Sprintf("(%s) REFERENCES %s", strings.Join(cols, ", "), sorted[0].RefTable)
	explicit := true
	for _, rc := range refCols {
		if rc == "" {
			explicit = false
			break
		}
	}
	if explicit {
		text += fmt.Sprintf("(%s)", strings.Join(refCols, ", "))
	} else {
		text += "（主键）"
	}
	for _, act := range [][2]string{{"ON DELETE", sorted[0].OnDelete}, {"ON UPDATE", sorted[0].OnUpdate}} {
		if act[1] != "" && !strings.EqualFold(act[1], "NO ACTION") {
			text += " " + act[0] + " " + act[1]
		}
	}
	return text
}

// repositoryContainsWord 判断大写 DDL 中是否出现指定大写词（词边界匹配）。
func repositoryContainsWord(upperText, upperWord string) bool {
	return repository.ContainsIdentifier(upperText, upperWord)
}

func nameOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func maxFKID(byID map[int][]domain.ForeignKeyInfo) int {
	highest := 0
	for id := range byID {
		if id > highest {
			highest = id
		}
	}
	return highest
}

// indexColumnList 生成索引的键列清单：列名按改名映射，并带上 PRAGMA index_xinfo
// 记录的每列排序选项（COLLATE / DESC）。键列被删除时返回 false。
func indexColumnList(idx repository.IndexFull, renamed map[string]string, finalNames map[string]bool) (string, bool) {
	if len(idx.ColDescs) != len(idx.Cols) || len(idx.ColColls) != len(idx.Cols) {
		return "", false
	}
	parts := make([]string, 0, len(idx.Cols))
	for i, c := range idx.Cols {
		mapped := nameOr(renamed[c], c)
		if !finalNames[mapped] {
			return "", false
		}
		// mapped 已确认属于重建后的列（新列名/改名后的列名在拷数据阶段校验过）
		q := identifier.Quote(mapped)
		// BINARY 是默认排序规则，只有非默认的才显式写出
		if coll := idx.ColColls[i]; coll != "" && !strings.EqualFold(coll, "BINARY") {
			qColl, err := identifier.ValidateAndQuote(coll)
			if err != nil {
				return "", false
			}
			q += " COLLATE " + qColl
		}
		if idx.ColDescs[i] {
			q += " DESC"
		}
		parts = append(parts, q)
	}
	return strings.Join(parts, ", "), true
}

// dependentViews 返回直接或间接引用 table 的视图，按依赖序排列（被依赖者在前）：
// 先删时逆序执行、重建时正序执行。引用关系按 SQL 文本的完整词匹配（与触发器一致），
// 误判只会让无关视图也被原样重建一次，不影响正确性。
func dependentViews(views []domain.ViewInfo, table string) []domain.ViewInfo {
	dep := []domain.ViewInfo{}
	isDep := map[string]bool{}
	// 闭包：反复扫描，直到没有新的视图因引用本表或已入选的视图而加入
	for changed := true; changed; {
		changed = false
		for _, v := range views {
			if isDep[v.Name] {
				continue
			}
			if !repository.ContainsIdentifier(v.SQL, table) && !mentionsAnyView(v.SQL, dep) {
				continue
			}
			isDep[v.Name] = true
			dep = append(dep, v)
			changed = true
		}
	}
	// 拓扑排序（DFS 后序：v 依赖的视图先于 v 输出）。正在访问中的视图被再次遇到，
	// 只可能是文本误判造成的互相引用（SQLite 不允许视图成环）——跳过即可
	ordered := make([]domain.ViewInfo, 0, len(dep))
	const (
		unvisited, visiting, done = 0, 1, 2
	)
	state := map[string]int{}
	var visit func(v domain.ViewInfo)
	visit = func(v domain.ViewInfo) {
		state[v.Name] = visiting
		for _, other := range dep {
			if state[other.Name] == unvisited && repository.ContainsIdentifier(v.SQL, other.Name) {
				visit(other)
			}
		}
		state[v.Name] = done
		ordered = append(ordered, v)
	}
	for _, v := range dep {
		if state[v.Name] == unvisited {
			visit(v)
		}
	}
	return ordered
}

// mentionsAnyView 判断 SQL 文本是否按"完整词"提到 views 中任一视图的名字。
func mentionsAnyView(sqlText string, views []domain.ViewInfo) bool {
	for _, v := range views {
		if repository.ContainsIdentifier(sqlText, v.Name) {
			return true
		}
	}
	return false
}

// collateOutsideTableUnique 判断建表语句里是否出现表级 UNIQUE (...) 之外的 COLLATE。
// 列级 COLLATE（name TEXT COLLATE NOCASE）决定该列所有比较与排序的规则，却不存在于
// 任何系统表，重建必然丢失；表级 UNIQUE (...) 内的 COLLATE 只作用于该唯一约束，
// 可由索引元数据还原。引号内的文本与注释不计。
func collateOutsideTableUnique(ddl string) bool {
	depth := 0       // 括号深度（表体 = 1，表级约束的列清单 = 2）
	uniqueDepth := 0 // 所处表级 UNIQUE 括号的深度，0 表示不在其中
	prev := ""       // 上一个单词（大写），用于识别 "UNIQUE ("
	for i := 0; i < len(ddl); {
		c := ddl[i]
		switch {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			i = skipQuotedIdentifier(ddl, i)
			prev = ""
		case c == '-' && i+1 < len(ddl) && ddl[i+1] == '-':
			for i < len(ddl) && ddl[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(ddl) && ddl[i+1] == '*':
			i += 2
			for i+1 < len(ddl) && !(ddl[i] == '*' && ddl[i+1] == '/') {
				i++
			}
			i = min(i+2, len(ddl))
		case c == '(':
			depth++
			if depth == 2 && prev == "UNIQUE" {
				uniqueDepth = depth
			}
			prev = ""
			i++
		case c == ')':
			if depth == uniqueDepth {
				uniqueDepth = 0
			}
			depth--
			prev = ""
			i++
		case isWordByte(c):
			j := i
			for j < len(ddl) && isWordByte(ddl[j]) {
				j++
			}
			word := strings.ToUpper(ddl[i:j])
			if word == "COLLATE" && uniqueDepth == 0 {
				return true
			}
			prev = word
			i = j
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		default:
			prev = "" // 逗号、运算符等隔断后，上一个单词不再紧邻左括号
			i++
		}
	}
	return false
}

// unrecoverableConstraint 返回建表语句里无法从系统表还原、重建必然丢失的子句名
// （没有则返回 ""）：约束上的 ON CONFLICT 冲突解决方式、外键上的 DEFERRABLE
// （PRAGMA table_info / index_list / foreign_key_list 都不记录它们）。
// 默认写法 NOT DEFERRABLE 不丢信息；引号内的文本与注释不计。
func unrecoverableConstraint(ddl string) string {
	prev := "" // 上一个裸单词（大写），用于识别 "ON CONFLICT" 与 "NOT DEFERRABLE"
	for i := 0; i < len(ddl); {
		c := ddl[i]
		switch {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			i = skipQuotedIdentifier(ddl, i)
			prev = ""
		case c == '-' && i+1 < len(ddl) && ddl[i+1] == '-':
			for i < len(ddl) && ddl[i] != '\n' {
				i++
			}
			prev = ""
		case c == '/' && i+1 < len(ddl) && ddl[i+1] == '*':
			i += 2
			for i+1 < len(ddl) && !(ddl[i] == '*' && ddl[i+1] == '/') {
				i++
			}
			i = min(i+2, len(ddl))
			prev = ""
		case isWordByte(c):
			j := i
			for j < len(ddl) && isWordByte(ddl[j]) {
				j++
			}
			word := strings.ToUpper(ddl[i:j])
			switch {
			case word == "CONFLICT" && prev == "ON":
				return "ON CONFLICT"
			case word == "DEFERRABLE" && prev != "NOT":
				return "DEFERRABLE"
			}
			prev = word
			i = j
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		default:
			prev = ""
			i++
		}
	}
	return ""
}

// skipQuotedIdentifier 跳过 ddl[i] 处引号开始的字符串字面量 / 引号标识符
// （单引号、双引号、反引号以连续两个相同引号转义；[...] 以右方括号结束、无转义），
// 返回结束引号之后的下标。
func skipQuotedIdentifier(ddl string, i int) int {
	quote := ddl[i]
	i++
	closing := quote
	if quote == '[' {
		closing = ']'
	}
	for i < len(ddl) {
		if ddl[i] == closing {
			if quote != '[' && i+1 < len(ddl) && ddl[i+1] == quote {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(ddl)
}

func isWordByte(c byte) bool {
	return c == '_' || c == '$' ||
		(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		c >= 0x80
}

func uniqueIndexName(table string, cols []string) string {
	// 索引名是新建的名字：由已有表名/列名派生时要替换白名单以外的字符，
	// 并按字符边界截断（多字节名字按字节截断会切出半个字符）
	base := "uq_" + identifier.Sanitize(table) + "_" + identifier.Sanitize(strings.Join(cols, "_"))
	return identifier.Clip(strings.ReplaceAll(base, " ", "_"), 60)
}

// quoteRedesignColumn 引用列在重建后的名字：新增列与改名后的列名是新建的名字，走白名单；
// 没改名的列是已有的名字，只要求能安全引用。
func quoteRedesignColumn(rc domain.RedesignColumn) (string, error) {
	name := nameOr(rc.NewName, rc.Name)
	if rc.Name == "" || (rc.NewName != "" && rc.NewName != rc.Name) {
		return identifier.ValidateAndQuote(name)
	}
	return identifier.QuoteExisting(name)
}

// hasRowidName 判断旧列或新列名是否占用了 SQLite 给隐式 rowid 保留的名字
// （rowid / _rowid_ / oid，不区分大小写）——此时这些名字解析到普通列，
// 不能拿来读写隐式 rowid。
func hasRowidName(cols []domain.ColumnInfo, names map[string]bool) bool {
	isRowidName := func(name string) bool {
		switch strings.ToLower(name) {
		case "rowid", "_rowid_", "oid":
			return true
		}
		return false
	}
	for _, c := range cols {
		if isRowidName(c.Name) {
			return true
		}
	}
	for name := range names {
		if isRowidName(name) {
			return true
		}
	}
	return false
}

func pkChanged(cols []domain.ColumnInfo, rd domain.TableRedesign) bool {
	old := map[string]bool{}
	for _, c := range cols {
		if c.PrimaryKey {
			old[c.Name] = true
		}
	}
	for _, rc := range rd.Columns {
		if rc.Name == "" {
			continue
		}
		if rc.PrimaryKey != old[rc.Name] {
			return true
		}
	}
	return false
}

func notNullTightened(cols []domain.ColumnInfo, rd domain.TableRedesign) bool {
	old := map[string]bool{}
	for _, c := range cols {
		old[c.Name] = c.NotNull
	}
	for _, rc := range rd.Columns {
		if rc.Name == "" {
			continue
		}
		if rc.NotNull && !old[rc.Name] {
			return true
		}
	}
	return false
}

func typeChanged(cols []domain.ColumnInfo, rd domain.TableRedesign) bool {
	old := map[string]string{}
	for _, c := range cols {
		old[c.Name] = strings.ToUpper(strings.TrimSpace(c.Type))
	}
	for _, rc := range rd.Columns {
		if rc.Name == "" {
			continue
		}
		if strings.ToUpper(strings.TrimSpace(rc.Type)) != old[rc.Name] {
			return true
		}
	}
	return false
}
