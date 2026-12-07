// Package appdata 管理应用配置目录中的 JSON 持久化数据
// （设置、最近打开记录、工作现场），位于用户 AppData 目录（文档 4.2）。
package appdata

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/redjack/redsqlite/domain"
)

const (
	appDirName     = "RedSQLite"
	settingsFile   = "settings.json"
	recentFile     = "recent.json"
	sessionFile    = "session.json"
	maxRecentItems = 10
)

// Store 线程安全地管理设置与最近打开记录。
type Store struct {
	mu      sync.Mutex
	dir     string
	s       domain.Settings
	recent  []domain.RecentEntry
	loaded  bool
	loadErr error
}

// New 返回基于默认配置目录的 Store。
func New() (*Store, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

// Dir 返回应用配置目录（%APPDATA%\RedSQLite）。
func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("获取用户配置目录失败: %w", err)
	}
	return filepath.Join(base, appDirName), nil
}

func (s *Store) ensureDir() error {
	return os.MkdirAll(s.dir, 0o755)
}

func (s *Store) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	s.s = domain.DefaultSettings()

	// 配置损坏（写到一半断电、被外部工具改坏）时坏文件挪到一旁保留、记日志，
	// 这里回落默认值；不留坏文件在原位——它每次启动都解析失败，而下次保存本来就会覆盖它
	var settings domain.Settings
	if readConfig(filepath.Join(s.dir, settingsFile), &settings) {
		s.s = mergeSettings(settings)
	}

	var recent []domain.RecentEntry
	if readConfig(filepath.Join(s.dir, recentFile), &recent) {
		s.recent = recent
	}
}

// readConfig 读入并解码一份配置 JSON，返回是否成功。文件不存在或内容损坏返回 false
// （由调用方回落默认值）；损坏的文件交给 quarantine 保留。
func readConfig(path string, into any) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if err := json.Unmarshal(data, into); err != nil {
		quarantine(path, err)
		return false
	}
	return true
}

// quarantine 把解析失败的配置文件挪成 <文件名>.corrupt（替换旧副本）并记日志。
func quarantine(path string, cause error) {
	backup := path + ".corrupt"
	if err := os.Rename(path, backup); err != nil {
		slog.Error("配置文件损坏，已回落默认值；损坏文件无法移走", "path", path, "err", cause, "moveErr", err)
		return
	}
	slog.Warn("配置文件损坏，已回落默认值（损坏文件保留为副本）", "path", path, "backup", backup, "err", cause)
}

func mergeSettings(s domain.Settings) domain.Settings {
	d := domain.DefaultSettings()
	if s.PageSize >= 10 && s.PageSize <= 1000 {
		d.PageSize = s.PageSize
	}
	if s.QueryTimeoutMs >= 1000 && s.QueryTimeoutMs <= 600000 {
		d.QueryTimeoutMs = s.QueryTimeoutMs
	}
	if s.MaxQueryRows >= 100 && s.MaxQueryRows <= 1000000 {
		d.MaxQueryRows = s.MaxQueryRows
	}
	d.EnableWAL = s.EnableWAL
	d.ExportRawCSV = s.ExportRawCSV
	d.DisableSessionRestore = s.DisableSessionRestore
	d.Theme = domain.ValidTheme(s.Theme)
	return d
}

// writeJSON 原子写入：先写同目录的临时文件，落盘后改名覆盖目标。直接 WriteFile 是
// 先截断后写，断电/崩溃时会留下空文件或半截 JSON，下次启动配置就全丢了。
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // 改名成功后临时路径已不存在，这次删除只会扑空

	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// CreateTemp 建的是 0600，恢复成常规文件权限
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Settings 返回当前设置。
func (s *Store) Settings() domain.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return s.s
}

// UpdateSettings 校验并保存设置。写入失败时内存与磁盘上的设置都保持原样。
func (s *Store) UpdateSettings(next domain.Settings) (domain.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	if err := s.ensureDir(); err != nil {
		return s.s, fmt.Errorf("创建配置目录失败: %w", err)
	}
	merged := mergeSettings(next)
	if err := writeJSON(filepath.Join(s.dir, settingsFile), merged); err != nil {
		return s.s, fmt.Errorf("保存设置失败: %w", err)
	}
	s.s = merged
	return s.s, nil
}

// Recent 返回最近打开列表（新的在前）。
func (s *Store) Recent() []domain.RecentEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	out := make([]domain.RecentEntry, len(s.recent))
	copy(out, s.recent)
	return out
}

// AddRecent 记录一次打开并去重、截断。
func (s *Store) AddRecent(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	entry := domain.RecentEntry{
		Path:     path,
		FileName: filepath.Base(path),
		OpenedAt: nowISO(),
	}
	list := make([]domain.RecentEntry, 0, maxRecentItems)
	list = append(list, entry)
	for _, e := range s.recent {
		if !samePath(e.Path, path) {
			list = append(list, e)
		}
	}
	if len(list) > maxRecentItems {
		list = list[:maxRecentItems]
	}
	s.recent = list
	s.persistRecent(list)
}

// RemoveRecent 从最近列表删除一条。
func (s *Store) RemoveRecent(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	list := make([]domain.RecentEntry, 0, len(s.recent))
	for _, e := range s.recent {
		if !samePath(e.Path, path) {
			list = append(list, e)
		}
	}
	s.recent = list
	s.persistRecent(list)
}

// ClearRecent 清空最近列表。
func (s *Store) ClearRecent() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	s.recent = nil
	s.persistRecent([]domain.RecentEntry{})
}

// LoadSession 读取上次的工作现场（体验优化 10）。每次都从磁盘读：它只在启动时读一次，
// 之后由前端反复覆盖，不在内存里留副本。没有记录或文件损坏时返回零值
// （损坏文件的隔离方式与其他配置相同）。
func (s *Store) LoadSession() domain.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var sess domain.Session
	if !readConfig(filepath.Join(s.dir, sessionFile), &sess) {
		return domain.Session{}
	}
	return sess
}

// SaveSession 原子写入工作现场。
func (s *Store) SaveSession(sess domain.Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDir(); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	if err := writeJSON(filepath.Join(s.dir, sessionFile), sess); err != nil {
		return fmt.Errorf("保存会话失败: %w", err)
	}
	return nil
}

// persistRecent 把最近列表落盘；失败只记日志（最近列表非关键数据，
// 磁盘满/权限问题时不应阻塞打开数据库的主流程）。
func (s *Store) persistRecent(list []domain.RecentEntry) {
	if err := s.ensureDir(); err != nil {
		slog.Warn("创建配置目录失败，最近列表未保存", "dir", s.dir, "err", err)
		return
	}
	path := filepath.Join(s.dir, recentFile)
	if err := writeJSON(path, list); err != nil {
		slog.Warn("保存最近列表失败", "path", path, "err", err)
	}
}
