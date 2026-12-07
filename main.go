package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/redjack/redsqlite/internal/appdata"
	"github.com/redjack/redsqlite/internal/logging"
	"github.com/redjack/redsqlite/internal/taskreg"
	"github.com/redjack/redsqlite/repository"
	"github.com/redjack/redsqlite/services"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

// appVersion 应用版本，生产构建由 Taskfile 的 APP_VERSION 经 -ldflags -X 注入。
var appVersion = "dev"

func main() {
	closer, logErr := logging.Setup(appVersion)
	defer closer()
	if logErr != nil {
		slog.Error("日志初始化降级为仅控制台输出", "err", logErr)
	}

	apps, err := appdata.New()
	if err != nil {
		slog.Error("初始化配置存储失败", "err", err)
		log.Fatalf("初始化配置存储失败: %v", err)
	}

	store := repository.NewStore()

	// 长任务登记表（体验优化 2）：导出/导入/表重建/传输/统计/查询都登记在这里，
	// 清单变化经事件推给前端。应用实例在下面才创建，发射时再取。
	tasks := taskreg.New(func(event string, data any) {
		if app := application.Get(); app != nil {
			app.Event.Emit(event, data)
		}
	})

	dbSvc := services.NewDatabaseService(store, apps, tasks)
	// 命令行参数 / 文件关联：双击 .db 文件时资源管理器把路径作为参数传进来（体验优化 6）。
	// 应用还没创建，这里只是登记，前端启动后来取。
	dbSvc.AddOpenFiles(services.ParseStartupFiles(os.Args[1:]))

	// 已有实例在运行时，让后面的 application.New 把参数交给它。授权要在交出去之前给：
	// 双击启动的这个进程由资源管理器拉起、持有前台权限，已有实例没有。
	instanceID := singleInstanceID()
	allowFirstInstanceForeground(instanceID)

	var mainWin *application.WebviewWindow
	app := application.New(application.Options{
		Name:        "RedSQLite",
		Description: "A lightweight SQLite desktop client",
		Services: []application.Service{
			application.NewService(dbSvc),
			application.NewService(services.NewSchemaService(store, tasks)),
			application.NewService(services.NewDataService(store, tasks)),
			application.NewService(services.NewQueryService(store, apps, tasks)),
			application.NewService(services.NewExportService(store, apps, tasks)),
			application.NewService(services.NewImportService(store, tasks)),
			application.NewService(services.NewFileService()),
			application.NewService(services.NewRecentService(apps)),
			application.NewService(services.NewSettingsService(apps)),
			application.NewService(services.NewSessionService(apps)),
			application.NewService(services.NewTransferService(store, tasks)),
			application.NewService(services.NewTaskService(tasks)),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		// 单实例：程序已在运行时再次启动（双击另一个 .db 文件）不新开窗口，
		// 把参数交给已有实例后以 0 退出
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: instanceID,
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				slog.Info("收到第二个实例转来的启动参数", "args", data.Args, "workDir", data.WorkingDir)
				dbSvc.AddOpenFiles(services.ParseStartupFilesIn(data.WorkingDir, data.Args))
				bringToFront(mainWin)
			},
			ExitCode: 0,
		},
	})

	mainWin = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "RedSQLite",
		Width:            1280,
		Height:           800,
		MinWidth:         960,
		MinHeight:        600,
		BackgroundColour: application.NewRGB(24, 26, 32),
		URL:              "/",
		// 允许把 .db 文件拖进窗口打开（体验优化 6）：前端根节点带 data-file-drop-target，
		// 运行时据此放行拖放，文件路径经 WindowFilesDropped 事件回到 Go
		EnableFileDrop: true,
	})
	mainWin.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		dbSvc.DropFiles(event.Context().DroppedFiles())
	})

	if err := app.Run(); err != nil {
		fmt.Println(err)
		slog.Error("应用退出异常", "err", err)
		log.Fatal(err)
	}
}

// singleInstanceID 单实例标识，跟可执行文件所在目录绑定：安装版、便携版、不同目录下的
// 构建各算各的实例，互不抢参数（同一份程序重复启动才会把参数交给已在运行的那个）。
func singleInstanceID() string {
	const base = "com.redjack.redsqlite"
	exe, err := os.Executable()
	if err != nil {
		return base
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir) // Windows 路径大小写不敏感
	}
	sum := sha256.Sum256([]byte(dir))
	return base + "-" + hex.EncodeToString(sum[:8])
}

// bringToFront 第二个实例带着参数启动时，把已有实例的窗口叫到用户面前：
// 最小化的先还原（不改最大化状态），再请求前台。不用 Restore：它会把最大化的窗口还原成普通大小。
func bringToFront(win *application.WebviewWindow) {
	if win == nil {
		return
	}
	if win.IsMinimised() {
		win.UnMinimise()
	}
	win.Show()
	win.Focus()
}
