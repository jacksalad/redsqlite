package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/appdata"
	"github.com/redjack/redsqlite/internal/sqliteutil"
	"github.com/redjack/redsqlite/internal/taskreg"
	"github.com/redjack/redsqlite/repository"
)

// queryCancel 记录某个连接当前正在执行的查询（V2.1：按连接取消）。
type queryCancel struct {
	gen    uint64
	cancel context.CancelFunc
}

// QueryService 执行任意 SQL（文档 7.5）。V2.1：按 connID 执行与取消。
// 查询同时登记到 taskreg（体验优化 2）：全局任务界面能看到并中止它。
type QueryService struct {
	store *repository.Store
	apps  *appdata.Store
	tasks *taskreg.Registry

	mu       sync.Mutex
	gen      uint64
	active   map[string]*queryCancel // connID → 当前查询
	manualTx map[string]bool         // connID → 停在 SQL 页手动开启的事务里（见 trackTx）
}

// NewQueryService 创建查询服务。
func NewQueryService(store *repository.Store, apps *appdata.Store, tasks *taskreg.Registry) *QueryService {
	return &QueryService{
		store:    store,
		apps:     apps,
		tasks:    tasks,
		active:   map[string]*queryCancel{},
		manualTx: map[string]bool{},
	}
}

// begin 开始一次执行：取消该连接上一个未完成的查询并登记新的取消句柄。
func (s *QueryService) begin(connID string, cancel context.CancelFunc) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.active[connID]; ok && old.cancel != nil {
		old.cancel()
	}
	s.gen++
	gen := s.gen
	s.active[connID] = &queryCancel{gen: gen, cancel: cancel}
	return gen
}

// finish 结束一次执行：仍是当前代数时清除登记。
func (s *QueryService) finish(connID string, gen uint64, cancel context.CancelFunc) {
	s.mu.Lock()
	if cur, ok := s.active[connID]; ok && cur.gen == gen {
		delete(s.active, connID)
	}
	s.mu.Unlock()
	cancel() // 幂等，及时释放 context 资源
}

// Execute 在指定连接上执行单条 SQL。开始前会取消该连接上一个未完成的查询。
func (s *QueryService) Execute(connID string, sqlText string) (domain.QueryResult, error) {
	normalized, err := sqliteutil.ValidateSingle(sqlText)
	if err != nil {
		return domain.QueryResult{}, err
	}

	baseCtx, err := s.store.Context(connID)
	if err != nil {
		return domain.QueryResult{}, err
	}

	timeout := s.apps.Settings().QueryTimeoutMs
	task, taskCtx := s.tasks.Start("query", connID, taskLabel(normalized), baseCtx)
	defer task.Done()
	ctx, cancel := context.WithTimeout(taskCtx, msDuration(timeout))
	gen := s.begin(connID, cancel)

	result, err := repository.NewQueryRepository(s.store, connID).Execute(ctx, normalized, s.apps.Settings().MaxQueryRows)

	s.finish(connID, gen, cancel)
	inTx := s.trackTx(connID, normalized, err)

	if err != nil {
		if errors.Is(err, context.Canceled) {
			return domain.QueryResult{}, fmt.Errorf("查询已中止")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return domain.QueryResult{}, fmt.Errorf("查询超时（可在设置中调整超时时间）")
		}
		slog.Error("执行 SQL 失败", "sql", sqlPreview(normalized), "err", err)
		return domain.QueryResult{}, err
	}
	result.InTransaction = inTx
	return result, nil
}

// 手动事务的状态变化：单条执行的事务控制语句对"连接是否停在事务里"的影响。
type txEffect int

const (
	txNone      txEffect = iota // 与事务无关
	txBegin                     // BEGIN
	txEnd                       // COMMIT / END / 不带 TO 的 ROLLBACK
	txSavepoint                 // SAVEPOINT：不在事务里时它会开启一个
)

// rollbackToRe 匹配 "ROLLBACK [TRANSACTION] TO …"：只退到保存点，事务还在。
var rollbackToRe = regexp.MustCompile(`(?i)^ROLLBACK\s+(?:TRANSACTION\s+)?TO\b`)

// txEffectOf 判断一条语句（已规范化）对事务状态的影响。只认首关键字。
func txEffectOf(normalized string) txEffect {
	switch sqliteutil.FirstKeyword(normalized) {
	case "BEGIN":
		return txBegin
	case "COMMIT", "END":
		return txEnd
	case "ROLLBACK":
		if rollbackToRe.MatchString(normalized) {
			return txNone
		}
		return txEnd
	case "SAVEPOINT":
		return txSavepoint
	}
	return txNone
}

// trackTx 记录连接是否停在 SQL 页手动开启的事务里，返回执行这条语句之后的状态。
// 事务开着的时候别的程序写不了这个库，网格里的修改也并入这个事务、随后的 ROLLBACK 会一并
// 撤掉，所以界面上必须看得见。SQLite 没有"当前是否在事务里"的查询，这里按执行过的事务控制
// 语句推算，执行失败时用报错原文纠正（"已经在事务里" / "没有活动的事务" / 语句自己触发了回滚）。
// 已知偏差：RELEASE 最外层保存点等于提交，但推算不知道保存点层级；触发器里 RAISE(ROLLBACK, …)
// 已把事务回滚，报错原文却与 RAISE(ABORT)（事务仍在）无法区分（都是 constraint failed: <消息> (1811)，
// 实测），只能维持"在事务里"——多显示一个标记，也好过漏掉真开着的事务。都要等下一条报错才纠正。
func (s *QueryService) trackTx(connID, normalized string, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	open := s.manualTx[connID]
	if err == nil {
		switch txEffectOf(normalized) {
		case txBegin:
			open = true
		case txEnd:
			open = false
		case txSavepoint:
			open = true
		}
	} else {
		var coder interface{ Code() int }
		isConstraint := errors.As(err, &coder) && coder.Code()&0xff == 19 // SQLITE_CONSTRAINT
		switch msg := err.Error(); {
		case strings.Contains(msg, "cannot start a transaction within a transaction"):
			open = true
		case strings.Contains(msg, "no transaction is active"), strings.Contains(msg, "abort due to ROLLBACK"):
			open = false
		case isConstraint && sqliteutil.RollsBackOnConflict(normalized):
			// 冲突处理是 ROLLBACK 的写入语句违反约束时，SQLite 连事务一起回滚，
			// 报错原文却与普通约束冲突一模一样（实测），只能看语句本身
			open = false
		}
	}
	if open {
		s.manualTx[connID] = true
	} else {
		delete(s.manualTx, connID)
	}
	return open
}

// taskLabel 生成任务清单里显示的 SQL 摘要：遮蔽字面量、压成一行、截到 60 个字符。
func taskLabel(sqlText string) string {
	oneLine := strings.Join(strings.Fields(sqlPreview(sqlText)), " ")
	if utf8.RuneCountInString(oneLine) > 60 {
		return string([]rune(oneLine)[:60]) + "…"
	}
	return oneLine
}

// sqlPreview 生成写进日志的 SQL 摘要：遮蔽字面量（失败的 INSERT/UPDATE 常带着口令、
// 令牌一类的值，排查问题用不到）后截取前缀，避免整条超长 SQL 刷屏。
func sqlPreview(sqlText string) string {
	const max = 200
	r := []rune(sqliteutil.MaskLiterals(sqlText))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}

// Cancel 取消指定连接正在执行的查询（文档 7.5）。
func (s *QueryService) Cancel(connID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.active[connID]; ok {
		if cur.cancel != nil {
			cur.cancel()
		}
		delete(s.active, connID)
	}
	return nil
}

// StatementSpans 返回各语句在 SQL 原文中的位置（UTF-16 下标），供前端"执行光标所在语句"。
// 纯文本分析，与连接无关；空输入返回空切片。
func (s *QueryService) StatementSpans(sqlText string) ([]domain.SqlSpan, error) {
	out := []domain.SqlSpan{}
	for _, sp := range sqliteutil.StatementSpans(sqlText) {
		out = append(out, domain.SqlSpan{Start: sp.Start, End: sp.End})
	}
	return out, nil
}

// Preview 逐条拆分 SQL 并给出类型与危险标记（V1.2 多语句确认对话框数据源）。
// 纯文本分析，与连接无关。返回条数即待执行语句数；空 SQL 返回错误。
func (s *QueryService) Preview(sqlText string) ([]domain.StatementPreview, error) {
	statements := sqliteutil.SplitStatements(sqlText)
	if len(statements) == 0 {
		return nil, sqliteutil.ErrEmptySQL
	}
	out := make([]domain.StatementPreview, 0, len(statements))
	for _, stmt := range statements {
		kind := "exec"
		if sqliteutil.Classify(stmt) == sqliteutil.KindQuery {
			kind = "query"
		}
		item := domain.StatementPreview{SQL: stmt, Kind: kind}
		if rep := sqliteutil.AnalyzeDangerous(stmt); rep.Dangerous {
			item.Dangerous = true
			item.Reason = rep.Reason
		}
		if sqliteutil.IsTransactionControl(stmt) {
			item.Dangerous = true
			// 单条执行是允许的：理由要说清楚手动事务的后果，而不是只提多语句的限制
			// （以前只写"多语句执行不能包含"，用户点了"仍然执行"后事务就无声地开着了）
			item.Reason = "显式事务控制：单独执行会改变这个连接的事务状态——BEGIN 之后的修改不会自动落盘，直到 COMMIT；ROLLBACK 会把它们全部撤销。与别的语句一起多语句执行时会被拒绝（多语句执行本身已在事务里）"
		}
		out = append(out, item)
	}
	return out, nil
}

// ExecuteBatch 多语句事务执行（V1.2）：逐条执行、任一失败整体回滚。
// 单条输入走 Execute 的普通路径（支持 VACUUM 等事务外语句）。
func (s *QueryService) ExecuteBatch(connID string, sqlText string) (domain.BatchResult, error) {
	statements := sqliteutil.SplitStatements(sqlText)
	if len(statements) == 0 {
		return domain.BatchResult{}, sqliteutil.ErrEmptySQL
	}
	if len(statements) == 1 {
		return domain.BatchResult{}, fmt.Errorf("单条语句请使用普通执行")
	}

	baseCtx, err := s.store.Context(connID)
	if err != nil {
		return domain.BatchResult{}, err
	}

	timeout := s.apps.Settings().QueryTimeoutMs
	task, taskCtx := s.tasks.Start("query", connID, fmt.Sprintf("执行 %d 条语句", len(statements)), baseCtx)
	defer task.Done()
	ctx, cancel := context.WithTimeout(taskCtx, msDuration(timeout))
	gen := s.begin(connID, cancel)

	result, err := repository.NewQueryRepository(s.store, connID).ExecuteBatch(ctx, statements, s.apps.Settings().MaxQueryRows)

	s.finish(connID, gen, cancel)

	if err != nil {
		if errors.Is(err, context.Canceled) {
			slog.Info("多语句执行已中止并回滚", "count", len(statements))
			return domain.BatchResult{}, fmt.Errorf("执行已中止，已回滚全部语句")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return domain.BatchResult{}, fmt.Errorf("查询超时（可在设置中调整超时时间）")
		}
		slog.Error("多语句执行失败", "count", len(statements), "err", err)
		return domain.BatchResult{}, err
	}
	if result.FailedIndex >= 0 {
		slog.Error("多语句中途回滚",
			"count", len(statements), "failedIndex", result.FailedIndex,
			"reason", result.Items[result.FailedIndex].Error)
	} else {
		slog.Info("多语句执行完成", "count", len(statements), "elapsedMs", result.TotalElapsedMs)
	}
	return result, nil
}

func msDuration(ms int) time.Duration {
	if ms <= 0 {
		ms = 30000
	}
	return time.Duration(ms) * time.Millisecond
}
