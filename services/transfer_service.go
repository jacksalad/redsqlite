package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/identifier"
	"github.com/redjack/redsqlite/internal/taskreg"
	"github.com/redjack/redsqlite/repository"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// TransferService 跨连接数据传输（V3.0）：在两个已打开连接之间复制表
// （仅结构 / 结构+数据，索引触发器默认连带）。两个连接各是独立 *sql.DB，
// 事务各自开，绝无跨库事务；目标侧失败整体回滚，源侧只读不受影响。
type TransferService struct {
	store *repository.Store
	tasks *taskreg.Registry
}

// NewTransferService 创建传输服务。tasks 用于登记传输这类长任务（可中止、带进度）。
func NewTransferService(store *repository.Store, tasks *taskreg.Registry) *TransferService {
	return &TransferService{store: store, tasks: tasks}
}

// TransferProgressEvent 传输进度事件名；data 为
// {targetConnId, targetTable, phase, copied, total}，phase: copy / finalize。
const TransferProgressEvent = "transfer:progress"

// validate 校验请求基本合法性，返回规范化后的请求。
// 源/目标必须是两个不同连接：同连接（同一 *sql.DB）下目标事务会占住
// 唯一连接（SetMaxOpenConns(1)），读源数据将死锁；同库复制表请走 SQL 页。
func (s *TransferService) validate(req domain.TransferRequest) (domain.TransferRequest, error) {
	req.SourceTable = strings.TrimSpace(req.SourceTable)
	req.TargetTable = strings.TrimSpace(req.TargetTable)
	if req.SourceConnID == "" || req.TargetConnID == "" {
		return req, fmt.Errorf("缺少源/目标连接")
	}
	if req.SourceConnID == req.TargetConnID {
		return req, fmt.Errorf("源与目标是同一连接：同库复制表请在 SQL 查询页执行 INSERT INTO ... SELECT")
	}
	if _, err := s.store.Context(req.SourceConnID); err != nil {
		return req, fmt.Errorf("源连接未打开")
	}
	if _, err := s.store.Context(req.TargetConnID); err != nil {
		return req, fmt.Errorf("目标连接未打开")
	}
	if req.SourceTable == "" || req.TargetTable == "" {
		return req, fmt.Errorf("缺少源表/目标表名")
	}
	// 源表是已有对象，只要求能安全引用；目标表名是新建的名字，走白名单
	if _, err := identifier.QuoteExisting(req.SourceTable); err != nil {
		return req, fmt.Errorf("源表名非法: %w", err)
	}
	if _, err := identifier.ValidateAndQuote(req.TargetTable); err != nil {
		return req, fmt.Errorf("目标表名非法: %w", err)
	}
	return req, nil
}

// PreviewTransfer 预检传输：读源 DDL 原文、行数预估、目标同名冲突与依赖提示。
func (s *TransferService) PreviewTransfer(req domain.TransferRequest) (domain.TransferPreview, error) {
	req, err := s.validate(req)
	if err != nil {
		return domain.TransferPreview{}, err
	}
	eng := repository.NewTransferRepository(s.store, req.SourceConnID, req.TargetConnID)
	ctx, err := s.store.Context(req.SourceConnID)
	if err != nil {
		return domain.TransferPreview{}, err
	}
	preview, err := eng.Preview(ctx, req.SourceTable)
	if err != nil {
		return domain.TransferPreview{}, err
	}
	preview.TargetTable = req.TargetTable

	targetSch := repository.NewSchemaRepository(s.store, req.TargetConnID)
	if s.store.ReadOnly(req.TargetConnID) {
		preview.Blocked = "目标连接以只读方式打开，无法写入"
		return preview, nil
	}
	// SQLite 标识符不区分 ASCII 大小写：目标库已有 USERS 时，users 同样算同名冲突
	if exists, err := targetSch.NameExistsFold(req.TargetTable); err != nil {
		return domain.TransferPreview{}, err
	} else if exists {
		preview.Blocked = fmt.Sprintf("目标库已存在同名对象 %q（不支持覆盖，请更换目标表名）", req.TargetTable)
		return preview, nil
	}

	// 外键引用的父表在目标库不存在：带数据传输会留下悬空引用（之后在目标库的本表上
	// 增删改一律报错），预检期阻断；仅传结构可以，提示先传被引用表
	missing, err := s.missingFKParents(req)
	if err != nil {
		return domain.TransferPreview{}, err
	}
	if len(missing) > 0 {
		names := strings.Join(missing, "、")
		if req.IncludeData {
			preview.Blocked = fmt.Sprintf("外键引用的表在目标库不存在（%s）：请先传输被引用表，或取消勾选「复制数据」只传结构", names)
			return preview, nil
		}
		preview.Warnings = append(preview.Warnings, fmt.Sprintf("外键引用的表在目标库不存在（%s）：之后向这张表写入数据前请先传输被引用表", names))
	}

	// 目标侧将执行的语句（表名已改写）。改写失败说明源 DDL 的形态不支持改名传输，
	// 在预检期就报出来，而不是等传输执行到一半回滚
	target, err := eng.TargetDDL(req, preview)
	if err != nil {
		return domain.TransferPreview{}, err
	}
	preview.TargetCreateDDL = target.CreateTable
	preview.TargetIndexDDLs = target.Indexes
	preview.TargetTriggerDDLs = target.Triggers

	preview.Warnings = append(preview.Warnings, s.transferWarnings(req, preview)...)
	return preview, nil
}

// missingFKParents 返回源表外键引用的、传输后在目标库依然不存在的父表名（去重排序）。
// 自引用不算：建表后父表就是目标表自己（改名传输时 REFERENCES 一并改写，见引擎 Apply）。
func (s *TransferService) missingFKParents(req domain.TransferRequest) ([]string, error) {
	fks, err := repository.NewSchemaRepository(s.store, req.SourceConnID).GetTableForeignKeys(req.SourceTable)
	if err != nil {
		return nil, err
	}
	targetSch := repository.NewSchemaRepository(s.store, req.TargetConnID)
	seen := map[string]bool{}
	var missing []string
	for _, fk := range fks {
		key := strings.ToLower(fk.RefTable)
		if key == "" || seen[key] || strings.EqualFold(fk.RefTable, req.SourceTable) {
			continue
		}
		seen[key] = true
		exists, err := targetSch.NameExistsFold(fk.RefTable)
		if err != nil {
			return nil, err
		}
		if !exists {
			missing = append(missing, fk.RefTable)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

// transferWarnings 汇总行为提示（自增计数、rowid 不保留、触发器依赖）。
func (s *TransferService) transferWarnings(req domain.TransferRequest, preview domain.TransferPreview) []string {
	var warnings []string
	if req.IncludeData && preview.RowCount > 0 {
		if strings.Contains(strings.ToUpper(preview.SourceDDL), "AUTOINCREMENT") {
			warnings = append(warnings, "AUTOINCREMENT 自增计数不随传输复制（目标表按当前最大值重新计）")
		}
		warnings = append(warnings, "无显式主键表的 rowid 不保留（目标侧行自动分配新 rowid）")
	}
	if req.IncludeTriggers && len(preview.TriggerDDLs) > 0 {
		warnings = append(warnings, "触发器将按原文重建：其引用的其他表若不在目标库，建触发器仍会成功，但相应数据操作将失败")
	}
	return warnings
}

// ApplyTransfer 执行传输（重新预检后执行）。目标侧 foreign_keys 在事务外
// 关闭（事务内是 no-op），结束后恢复；任一步失败目标侧整体回滚。
// 复制完成后、提交前清点新表的外键违例并随结果上报（数据层面的悬空引用不阻断）。
func (s *TransferService) ApplyTransfer(req domain.TransferRequest) (domain.TransferResult, error) {
	start := time.Now()
	req, err := s.validate(req)
	if err != nil {
		return domain.TransferResult{}, err
	}
	preview, err := s.PreviewTransfer(req)
	if err != nil {
		return domain.TransferResult{}, err
	}
	if preview.Blocked != "" {
		return domain.TransferResult{}, fmt.Errorf("%s", preview.Blocked)
	}

	eng := repository.NewTransferRepository(s.store, req.SourceConnID, req.TargetConnID)
	base, err := s.store.Context(req.TargetConnID)
	if err != nil {
		return domain.TransferResult{}, err
	}
	// 登记在目标连接名下：关闭目标连接时一并取消
	task, ctx := s.tasks.Start("transfer", req.TargetConnID, "传输到 "+req.TargetTable, base)
	defer task.Done()

	// 目标侧外键约束事务外切换（沿用表重建经验），单连接无并发窗口
	targetSch := repository.NewSchemaRepository(s.store, req.TargetConnID)
	fkWasOn := targetSch.ForeignKeysEnabled()
	if err := targetSch.SetForeignKeys(false); err != nil {
		return domain.TransferResult{}, err
	}
	defer func() {
		if err := targetSch.SetForeignKeys(fkWasOn); err != nil {
			slog.Error("恢复目标连接外键约束失败", "connID", req.TargetConnID, "err", err)
		}
	}()

	total := preview.RowCount
	emit := func(phase string, copied int64) {
		task.SetProgress(copied, total, phase)
		app := application.Get()
		if app == nil {
			return // 单元测试环境无应用实例
		}
		app.Event.Emit(TransferProgressEvent, map[string]any{
			"targetConnId": req.TargetConnID, "targetTable": req.TargetTable,
			"phase": phase, "copied": copied, "total": total,
		})
	}

	out, err := eng.Apply(ctx, req, emit)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			slog.Info("跨连接传输已取消并回滚", "target", req.TargetConnID+"."+req.TargetTable)
			return domain.TransferResult{}, fmt.Errorf("传输已取消，目标库未改动")
		}
		slog.Error("跨连接传输失败", "source", req.SourceConnID+"."+req.SourceTable,
			"target", req.TargetConnID+"."+req.TargetTable, "err", err)
		return domain.TransferResult{}, err
	}
	slog.Info("跨连接传输完成", "source", req.SourceConnID+"."+req.SourceTable,
		"target", req.TargetConnID+"."+req.TargetTable, "rows", out.Copied, "fkViolations", out.FKViolations)
	return domain.TransferResult{
		RowsCopied: out.Copied, FKViolations: out.FKViolations, ElapsedMs: time.Since(start).Milliseconds(),
	}, nil
}
