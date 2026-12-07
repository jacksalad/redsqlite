package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/csvimport"
	"github.com/redjack/redsqlite/internal/schemadsl"
	"github.com/redjack/redsqlite/internal/tabular"
	"github.com/redjack/redsqlite/internal/taskreg"
	"github.com/redjack/redsqlite/internal/xlsximport"
	"github.com/redjack/redsqlite/repository"
)

// ImportService 数据导入向导（V1.2 CSV；V2.5 增加 Excel .xlsx）：
// 选文件 → 预览 → 列映射 → 事务导入。Excel 先选工作表。
type ImportService struct {
	store *repository.Store
	tasks *taskreg.Registry
}

// NewImportService 创建导入服务。
func NewImportService(store *repository.Store, tasks *taskreg.Registry) *ImportService {
	return &ImportService{store: store, tasks: tasks}
}

// PickImportFile 弹出原生文件选择对话框（CSV / Excel），
// 返回所选绝对路径；用户取消时返回空字符串。
func (s *ImportService) PickImportFile() (string, error) {
	app := applicationGet()
	if app == nil {
		return "", errApplicationNotReady
	}
	path, err := app.Dialog.OpenFile().
		SetTitle("选择要导入的表格文件").
		CanChooseFiles(true).
		CanChooseDirectories(false).
		AddFilter("CSV / Excel 文件", "*.csv;*.txt;*.tsv;*.xlsx;*.xlsm").
		AddFilter("所有文件", "*.*").
		PromptForSingleSelection()
	if err != nil {
		return "", wrapDialogError(err)
	}
	return path, nil
}

// ListSheets 列出 Excel 工作簿的工作表（CSV 返回错误）。
func (s *ImportService) ListSheets(path string) ([]xlsximport.SheetInfo, error) {
	sheets, err := xlsximport.Sheets(path)
	if err != nil {
		slog.Error("列出工作表失败", "path", path, "err", err)
		return nil, err
	}
	return sheets, nil
}

// PreviewImport 预览表格前 50 行。按扩展名路由：.xlsx/.xlsm 走 Excel
// （sheet 为空时用第一个工作表），其余走 CSV。hasHeader 为 true 时首行作为列名。
// encoding / delim 只对 CSV 生效：空 = 自动识别，预览的 Encoding / Delim 报告实际采用的值。
func (s *ImportService) PreviewImport(path string, sheet string, hasHeader bool, encoding string, delim string) (tabular.Preview, error) {
	var (
		preview tabular.Preview
		err     error
	)
	if isExcelPath(path) {
		preview, err = xlsximport.Parse(path, sheet, hasHeader)
	} else {
		preview, err = csvimport.Parse(path, hasHeader, csvimport.Options{Encoding: encoding, Delim: delim})
	}
	if err != nil {
		slog.Error("预览导入文件失败", "path", path, "sheet", sheet, "err", err)
		return tabular.Preview{}, err
	}
	return preview, nil
}

// prepareNewTable 把"导入到新表"的请求补全：表名与列名按新建名字的规则校验、确认库里没有
// 同名对象，建表语句由 schemadsl 生成后放在不入 JSON 的 CreateSQL 里（客户端无法注入 SQL），
// 列映射按列定义生成（来源列与表列一一对应），客户端传来的 Table / Mapping 一律覆盖。
func (s *ImportService) prepareNewTable(connID string, req *tabular.ImportRequest) error {
	spec := req.NewTable
	if len(spec.Columns) == 0 {
		return fmt.Errorf("新表至少需要定义一个字段")
	}
	cols := make([]domain.ColumnSpec, len(spec.Columns))
	req.Mapping = make([]string, len(spec.Columns))
	for i, c := range spec.Columns {
		cols[i] = domain.ColumnSpec{Name: c.Name, Type: c.Type}
		req.Mapping[i] = c.Name
	}
	createSQL, err := schemadsl.BuildCreateTable(domain.CreateTableSpec{Table: spec.Name, Columns: cols})
	if err != nil {
		return err
	}
	exists, err := repository.NewSchemaRepository(s.store, connID).NameExistsFold(spec.Name)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("库里已经有名为 %q 的表、视图或其他对象，请换一个表名", spec.Name)
	}
	req.Table = spec.Name
	req.CreateSQL = createSQL
	return nil
}

// Import 按列映射把表格数据导入目标表（单个事务，失败整体回滚）。
// req.NewTable 非空时是"导入到新表"：建表与导入在同一事务里，任一步失败都不留痕迹。
// 导入是长任务：登记到 taskreg，可中止（中止即回滚）并带进度。
func (s *ImportService) Import(connID string, req tabular.ImportRequest) (tabular.Result, error) {
	if s.store.ReadOnly(connID) {
		return tabular.Result{}, &simpleError{"数据库以只读方式打开，无法导入"}
	}
	if req.NewTable != nil {
		if err := s.prepareNewTable(connID, &req); err != nil {
			return tabular.Result{}, err
		}
	}
	db, err := s.store.DB(connID)
	if err != nil {
		return tabular.Result{}, err
	}
	base, err := s.store.Context(connID)
	if err != nil {
		return tabular.Result{}, err
	}
	task, ctx := s.tasks.Start("import", connID, "导入到 "+req.Table, base)
	defer task.Done()
	progress := func(inserted int64) { task.SetProgress(inserted, 0, "import") }

	var result tabular.Result
	if isExcelPath(req.Path) {
		result, err = xlsximport.Import(ctx, db, req, progress)
	} else {
		result, err = csvimport.Import(ctx, db, req, progress)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			slog.Info("导入已取消并回滚", "path", req.Path, "table", req.Table)
			return tabular.Result{}, fmt.Errorf("导入已取消，已写入的数据已回滚")
		}
		slog.Error("导入数据失败", "path", req.Path, "sheet", req.Sheet, "table", req.Table, "err", err)
		return tabular.Result{}, err
	}
	slog.Info("已导入数据", "path", req.Path, "sheet", req.Sheet, "table", req.Table, "inserted", result.Inserted)
	return result, nil
}

// isExcelPath 按扩展名判断是否走 Excel 导入管线。
func isExcelPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".xlsx", ".xlsm":
		return true
	}
	return false
}
