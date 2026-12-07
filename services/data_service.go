package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/taskreg"
	"github.com/redjack/redsqlite/repository"
)

// ErrSuperseded 浏览请求被更新的请求取代（P2-15）。
// 前端按序号丢弃过期结果，不会展示这个错误；服务层用它区分"被取代"与真正的失败。
var ErrSuperseded = errors.New("请求已被更新的请求取代")

// browseJob 进行中的浏览请求（取数或行数统计）：ctx 由连接的基础 context 派生，
// 被更新的请求取代时以 ErrSuperseded 为原因取消，连接关闭时随基础 context 取消。
type browseJob struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
}

// superseded 报告请求是否被更新的请求取代（区别于连接关闭引起的取消）。
func (j *browseJob) superseded() bool {
	return errors.Is(context.Cause(j.ctx), ErrSuperseded)
}

// DataService 分页查询、编辑、插入、删除（文档 7.4）。
// V2.1：所有方法以 connID 指定目标连接，仓库按连接临时构造。
//
// 每个连接只有一个句柄，慢请求跑着的时候同库的其他请求一律排队。浏览场景里
// 被取代的请求（同一张表更早的取数、过期的行数统计）结果本来就会被前端丢弃，
// 却照样占着连接，所以登记在册，新请求到来时立即中断旧的：
//   - pages：按 连接+表 记录进行中的取数请求（其他表的请求互不干扰）；
//   - counts：按 连接 记录进行中的行数统计（大表 COUNT(*) 是全表扫描，
//     相对任何新的取数请求都已过期）。
type DataService struct {
	store *repository.Store
	tasks *taskreg.Registry

	mu     sync.Mutex
	pages  map[string]*browseJob
	counts map[string]*browseJob
}

// NewDataService 创建数据服务。
func NewDataService(store *repository.Store, tasks *taskreg.Registry) *DataService {
	return &DataService{store: store, tasks: tasks}
}

// GetTableData 分页读取表数据。
func (s *DataService) GetTableData(connID string, req domain.TableDataRequest) (domain.TableData, error) {
	base, err := s.store.Context(connID)
	if err != nil {
		return domain.TableData{}, err
	}
	job, done := s.begin(&s.pages, connID+"\x00"+req.Table, base)
	defer done()
	// 上一次加载遗留的行数统计已经过期，别让它占着连接让本次取数排队
	s.supersede(&s.counts, connID)

	result, err := repository.NewDataRepository(s.store, connID).GetTableData(job.ctx, req)
	if err != nil {
		if job.superseded() {
			slog.Debug("取数请求已被新请求取代", "connID", connID, "table", req.Table)
			return domain.TableData{}, ErrSuperseded
		}
		slog.Error("读取表数据失败", "table", req.Table, "err", err)
		return domain.TableData{}, err
	}
	return result, nil
}

// CountTableRows 异步统计行数（V1.1：翻页不再阻塞在 COUNT(*) 上）。
// 可同时带快速文本过滤与结构化筛选（V3.0）。
// 每个连接同时只保留最新一次统计：新的统计开始前先中断该连接上进行中的旧统计。
// 统计也登记到 taskreg（体验优化 2）：带筛选的大表统计是全表扫描，可以从全局任务界面中止。
func (s *DataService) CountTableRows(connID string, table string, filter string, conditions []domain.FilterCondition) (int64, error) {
	base, err := s.store.Context(connID)
	if err != nil {
		return 0, err
	}
	task, taskCtx := s.tasks.Start("count", connID, "统计 "+table+" 的行数", base)
	defer task.Done()

	job, done := s.begin(&s.counts, connID, taskCtx)
	defer done()

	total, err := repository.NewDataRepository(s.store, connID).CountFiltered(job.ctx, table, filter, conditions)
	if err != nil {
		if job.superseded() || errors.Is(context.Cause(job.ctx), taskreg.ErrCancelled) {
			// 被取代或被用户取消：结果作废，与真正的失败区分开
			slog.Debug("行数统计已被新请求取代或取消", "connID", connID, "table", table)
			return 0, ErrSuperseded
		}
		slog.Error("统计行数失败", "table", table, "err", err)
		return 0, err
	}
	return total, nil
}

// begin 登记一次浏览请求：先取代 reg 里同键的旧请求，再以 base 派生出可取消的 ctx。
// 返回的 done 在请求结束时调用：取消 ctx 并注销登记（只注销自己，不误删接替者）。
func (s *DataService) begin(reg *map[string]*browseJob, key string, base context.Context) (*browseJob, func()) {
	s.supersede(reg, key)
	ctx, cancel := context.WithCancelCause(base)
	job := &browseJob{ctx: ctx, cancel: cancel}
	s.mu.Lock()
	if *reg == nil {
		*reg = map[string]*browseJob{}
	}
	(*reg)[key] = job
	s.mu.Unlock()
	return job, func() {
		cancel(nil)
		s.mu.Lock()
		if (*reg)[key] == job {
			delete(*reg, key)
		}
		s.mu.Unlock()
	}
}

// supersede 中断 reg 里登记的 key 对应的进行中请求（没有则无操作）。
func (s *DataService) supersede(reg *map[string]*browseJob, key string) {
	s.mu.Lock()
	old := (*reg)[key]
	s.mu.Unlock()
	if old != nil {
		old.cancel(ErrSuperseded)
	}
}

// InsertRow 插入一行，返回 LastInsertId。
func (s *DataService) InsertRow(connID string, table string, values map[string]any) (int64, error) {
	ctx, err := s.store.Context(connID)
	if err != nil {
		return 0, err
	}
	id, err := repository.NewDataRepository(s.store, connID).InsertRow(ctx, table, values)
	if err != nil {
		slog.Error("插入行失败", "table", table, "err", err)
		return 0, err
	}
	return id, nil
}

// UpdateCell 更新单元格。key 为主键值或 rowid。
func (s *DataService) UpdateCell(connID string, table string, key map[string]any, column string, value any) (int64, error) {
	ctx, err := s.store.Context(connID)
	if err != nil {
		return 0, err
	}
	if column == "" {
		return 0, fmt.Errorf("缺少要更新的列名")
	}
	n, err := repository.NewDataRepository(s.store, connID).UpdateCell(ctx, table, key, column, value)
	if err != nil {
		slog.Error("更新单元格失败", "table", table, "column", column, "err", err)
		return 0, err
	}
	return n, nil
}

// GetCellBlob 读取单元格完整 BLOB 内容（V2.5：列表标记只有 64 KB 预览）。
func (s *DataService) GetCellBlob(connID string, table string, key map[string]any, column string) (domain.BinaryContent, error) {
	ctx, err := s.store.Context(connID)
	if err != nil {
		return domain.BinaryContent{}, err
	}
	content, err := repository.NewDataRepository(s.store, connID).GetCellBlob(ctx, table, key, column)
	if err != nil {
		slog.Error("读取单元格 BLOB 失败", "table", table, "column", column, "err", err)
		return domain.BinaryContent{}, err
	}
	return content, nil
}

// GetCellText 读取单元格的完整文本（体验优化 7：列表里的长文本只有预览），按 UTF-8 字节 Base64 返回。
func (s *DataService) GetCellText(connID string, table string, key map[string]any, column string) (domain.BinaryContent, error) {
	ctx, err := s.store.Context(connID)
	if err != nil {
		return domain.BinaryContent{}, err
	}
	content, err := repository.NewDataRepository(s.store, connID).GetCellText(ctx, table, key, column)
	if err != nil {
		slog.Error("读取单元格文本失败", "table", table, "column", column, "err", err)
		return domain.BinaryContent{}, err
	}
	return content, nil
}

// DeleteRows 在事务中删除多行，返回删除行数。
func (s *DataService) DeleteRows(connID string, table string, keys []map[string]any) (int64, error) {
	ctx, err := s.store.Context(connID)
	if err != nil {
		return 0, err
	}
	n, err := repository.NewDataRepository(s.store, connID).DeleteRows(ctx, table, keys)
	if err != nil {
		slog.Error("删除行失败", "table", table, "count", len(keys), "err", err)
		return 0, err
	}
	return n, nil
}

// DuplicateRows 在事务中复制选中的行（V2.5）。
// 单列 INTEGER 主键不参与复制（新行取新自增值）；其他主键/唯一
// 约束冲突时整体回滚并报错。
func (s *DataService) DuplicateRows(connID string, table string, keys []map[string]any) (int64, error) {
	ctx, err := s.store.Context(connID)
	if err != nil {
		return 0, err
	}
	n, err := repository.NewDataRepository(s.store, connID).DuplicateRows(ctx, table, keys)
	if err != nil {
		slog.Error("复制行失败", "table", table, "count", len(keys), "err", err)
		return 0, err
	}
	return n, nil
}
