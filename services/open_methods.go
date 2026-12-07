package services

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// 打开数据库的三种新方式（体验优化 6）：新建空库、命令行参数（文件关联）、拖拽到窗口。

// EventOpenFiles "有数据库文件等着打开"的应用事件，数据是这次新增的文件数。
// 事件只起提醒作用：启动参数、第二个实例带来的参数、拖放到窗口的文件都先登记进
// DatabaseService 的队列再发事件，前端收到后一律调 TakeOpenFiles 取走全部——
// 应用启动阶段（前端还没监听事件时）登记的文件由前端启动时的那一次取走，不会丢。
const EventOpenFiles = "database:openFiles"

// EventNotice "给用户看一句提示"的应用事件，数据是消息文本。拖放这类不经前端发起的
// 操作没有别的反馈渠道，后端的提示经它交给前端弹出。
const EventNotice = "app:notice"

// errDatabaseExists 新建数据库时目标文件已存在且没有显式允许覆盖。界面据此弹出覆盖确认。
var errDatabaseExists = errors.New("目标文件已存在")

// ParseStartupFiles 从一组命令行参数（或拖放进来的文件）里挑出可以打开的数据库文件：
// 只认 .db / .sqlite / .sqlite3 / .db3 扩展名且确实存在的普通文件，忽略选项与目录；
// 相对路径按当前进程的工作目录转成绝对路径，顺序不变。
func ParseStartupFiles(args []string) []string {
	return parseStartupFiles("", args)
}

// ParseStartupFilesIn 同 ParseStartupFiles，但相对路径按 workDir 解析。
// 第二个实例带来的参数要按它自己的工作目录解析，而不是按当前进程的。
func ParseStartupFilesIn(workDir string, args []string) []string {
	return parseStartupFiles(workDir, args)
}

func parseStartupFiles(workDir string, args []string) []string {
	out := []string{}
	for _, arg := range args {
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		if workDir != "" && !filepath.IsAbs(arg) {
			arg = filepath.Join(workDir, arg)
		}
		switch strings.ToLower(filepath.Ext(arg)) {
		case ".db", ".sqlite", ".sqlite3", ".db3":
		default:
			continue
		}
		st, err := os.Stat(arg)
		if err != nil || st.IsDir() {
			continue
		}
		abs, err := filepath.Abs(arg)
		if err != nil {
			continue
		}
		out = append(out, abs)
	}
	return out
}

// AddOpenFiles 把要打开的数据库文件（已解析好的绝对路径）交给前端：先登记进队列，
// 再发事件提醒。应用还没创建时只登记不发，前端启动时会来取。
func (s *DatabaseService) AddOpenFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	s.openMu.Lock()
	s.openQueue = append(s.openQueue, paths...)
	s.openMu.Unlock()
	slog.Info("登记待打开的数据库文件", "paths", paths)
	if app := applicationGet(); app != nil {
		app.Event.Emit(EventOpenFiles, len(paths))
	}
}

// DropFiles 处理拖放到窗口上的文件：其中的数据库文件交给前端打开，一个都不是的话提示用户。
// 用户拖放时看得到"松开以打开"的遮罩，拖进来的却不是数据库文件，不能没有下文。
func (s *DatabaseService) DropFiles(files []string) {
	if len(files) == 0 {
		return
	}
	accepted := ParseStartupFiles(files)
	if len(accepted) > 0 {
		s.AddOpenFiles(accepted)
		return
	}
	slog.Info("拖放的文件不是数据库，已忽略", "files", files)
	s.Notice("拖进来的不是 SQLite 数据库文件，无法打开（支持 .db / .sqlite / .sqlite3 / .db3）")
}

// Notice 发一句提示给用户（经 EventNotice 事件）。
func (s *DatabaseService) Notice(message string) {
	if app := applicationGet(); app != nil {
		app.Event.Emit(EventNotice, message)
	}
}

// TakeOpenFiles 取走全部待打开的数据库文件并清空队列。
func (s *DatabaseService) TakeOpenFiles() []string {
	s.openMu.Lock()
	defer s.openMu.Unlock()
	out := s.openQueue
	s.openQueue = nil
	return out
}

// PickNewDatabasePath 弹出"新建数据库"的保存对话框；用户取消时返回空字符串。
func (s *DatabaseService) PickNewDatabasePath() (string, error) {
	app := applicationGet()
	if app == nil {
		return "", errApplicationNotReady
	}
	path, err := app.Dialog.SaveFile().
		SetMessage("新建 SQLite 数据库").
		SetFilename("untitled.db").
		AddFilter("SQLite 数据库", "*.db;*.sqlite;*.sqlite3").
		CanCreateDirectories(true).
		PromptForSingleSelection()
	if err != nil {
		return "", wrapDialogError(err)
	}
	return path, nil
}

// CreateDatabaseFile 新建一个空的数据库文件并返回实际路径（没写扩展名时补 .db）；
// 建好后由前端按正常流程打开。目标文件已存在时必须显式 overwrite——覆盖会连同桌边的
// -wal / -shm / -journal 一起删掉，所以界面要先让用户确认。正在本应用里打开的文件一律不能覆盖。
func (s *DatabaseService) CreateDatabaseFile(path string, overwrite bool) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("请选择保存位置")
	}
	if filepath.Ext(path) == "" {
		path += ".db"
	}
	if _, err := os.Stat(path); err == nil {
		if s.store.IsOpen(path) {
			return "", fmt.Errorf("%s 正在当前应用里打开，不能覆盖；请先关闭它", filepath.Base(path))
		}
		if !overwrite {
			return "", errDatabaseExists
		}
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("覆盖已有文件失败: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("无法访问目标位置: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("创建目录失败: %w", err)
	}
	// 零长度的文件就是一个合法的空 SQLite 数据库，打开时再由驱动初始化
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		return "", fmt.Errorf("创建数据库文件失败: %w", err)
	}
	slog.Info("已新建数据库文件", "path", path, "overwrite", overwrite)
	return path, nil
}
