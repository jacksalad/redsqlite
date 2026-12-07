package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/redjack/redsqlite/internal/appdata"
	"github.com/redjack/redsqlite/internal/exporter"
	"github.com/redjack/redsqlite/internal/identifier"
	"github.com/redjack/redsqlite/internal/sqliteutil"
	"github.com/redjack/redsqlite/internal/taskreg"
	"github.com/redjack/redsqlite/repository"
)

// ExportService 导出 CSV / JSON / XLSX（文档 6.6）。导出是长任务：登记到 taskreg
// （可中止、带进度），读连接按日志模式选择（见 repository.Store.ExportConn）。
type ExportService struct {
	store *repository.Store
	apps  *appdata.Store
	tasks *taskreg.Registry
}

// NewExportService 创建导出服务。
func NewExportService(store *repository.Store, apps *appdata.Store, tasks *taskreg.Registry) *ExportService {
	return &ExportService{store: store, apps: apps, tasks: tasks}
}

// options 按用户设置生成导出选项：CSV 的公式前缀转义默认开启。
func (s *ExportService) options() exporter.Options {
	return exporter.Options{EscapeFormulas: !s.apps.Settings().ExportRawCSV}
}

// PickExportPath 弹出原生保存对话框。defaultName 不含扩展名。
// 用户取消时返回空字符串。
func (s *ExportService) PickExportPath(defaultName string, format string) (string, error) {
	app := applicationGet()
	if app == nil {
		return "", errApplicationNotReady
	}
	ext, filterName := "*.csv", "CSV 文件"
	if format == exporter.FormatJSON {
		ext, filterName = "*.json", "JSON 文件"
	} else if format == exporter.FormatXLSX {
		ext, filterName = "*.xlsx", "Excel 文件"
	}
	path, err := app.Dialog.SaveFile().
		SetMessage("导出数据").
		SetFilename(defaultName).
		AddFilter(filterName, ext).
		CanCreateDirectories(true).
		PromptForSingleSelection()
	if err != nil {
		return "", wrapDialogError(err)
	}
	return path, nil
}

// ExportQueryResult 重新执行查询并流式导出全部结果（不受行数限制）。
func (s *ExportService) ExportQueryResult(connID string, sqlText string, format string, path string) (exporter.Result, error) {
	normalized, err := sqliteutil.ValidateSingle(sqlText)
	if err != nil {
		return exporter.Result{}, err
	}
	if sqliteutil.Classify(normalized) != sqliteutil.KindQuery {
		return exporter.Result{}, fmt.Errorf("仅支持导出 SELECT / PRAGMA / EXPLAIN 查询结果")
	}
	// 导出会重新执行 SQL：带 RETURNING 的写入虽然按查询分类（要取回返回行），
	// 重新执行会再写一遍数据，必须拒绝
	if sqliteutil.IsWriteReturning(normalized) {
		return exporter.Result{}, fmt.Errorf("带 RETURNING 的写入语句会重新执行并再次修改数据，不能导出；如需保存返回的行请直接查询表")
	}

	result, err := s.export(connID, "导出查询结果", normalized, format, path)
	if err != nil {
		slog.Error("导出查询结果失败", "path", path, "err", err)
		return exporter.Result{}, err
	}
	slog.Info("已导出查询结果", "path", path, "rows", result.Rows, "truncated", result.Truncated)
	return result, nil
}

// ExportTable 流式导出整张表数据。
func (s *ExportService) ExportTable(connID string, table string, format string, path string) (exporter.Result, error) {
	quoted, err := identifier.QuoteExisting(table)
	if err != nil {
		return exporter.Result{}, fmt.Errorf("表名非法: %w", err)
	}
	result, err := s.export(connID, "导出表 "+table, fmt.Sprintf("SELECT * FROM %s", quoted), format, path)
	if err != nil {
		slog.Error("导出表失败", "table", table, "path", path, "err", err)
		return exporter.Result{}, err
	}
	slog.Info("已导出表", "table", table, "path", path, "rows", result.Rows, "truncated", result.Truncated)
	return result, nil
}

// export 导出的公共流程：登记任务（可中止、带进度）、选读连接、把取消转成明确的提示。
// 导出先写临时文件，取消或失败时由 exporter 清掉，目标位置不受影响。
func (s *ExportService) export(connID, label, sqlText, format, path string) (exporter.Result, error) {
	base, err := s.store.Context(connID)
	if err != nil {
		return exporter.Result{}, err
	}
	task, ctx := s.tasks.Start("export", connID, label, base)
	defer task.Done()

	db, release, err := s.store.ExportConn(connID)
	if err != nil {
		return exporter.Result{}, err
	}
	defer release()

	opts := s.options()
	opts.OnProgress = func(rows int64) { task.SetProgress(rows, 0, "export") }
	result, err := exporter.ExportWithOptions(ctx, db, sqlText, format, path, opts)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			slog.Info("导出已取消", "label", label, "path", path)
			return exporter.Result{}, fmt.Errorf("导出已取消")
		}
		return exporter.Result{}, err
	}
	return result, nil
}
