package appdata

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/redjack/redsqlite/domain"
)

// 回归（P3-23）：旧版 settings.json 里没有 exportRawCSV 键，加载后必须落在安全的一侧
// （公式前缀转义开启），不能因为零值是 false 而变成原样导出。
func TestSettingsLegacyFileKeepsFormulaEscape(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"pageSize": 200, "queryTimeoutMs": 30000, "enableWAL": true, "maxQueryRows": 10000, "theme": "dark"}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	got := (&Store{dir: dir}).Settings()
	if got.ExportRawCSV {
		t.Errorf("旧版配置没有 exportRawCSV，不应变成原样导出: %+v", got)
	}
	if got.PageSize != 200 || !got.EnableWAL || got.Theme != domain.ThemeDark {
		t.Errorf("旧版配置的其他设置应正常加载: %+v", got)
	}
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	return &Store{dir: dir}
}

func TestSettingsRoundTrip(t *testing.T) {
	s := newTestStore(t)

	got := s.Settings()
	if got != domain.DefaultSettings() {
		t.Fatalf("默认设置错误: %+v", got)
	}

	updated, err := s.UpdateSettings(domain.Settings{
		PageSize: 50, QueryTimeoutMs: 5000, EnableWAL: true, MaxQueryRows: 100000,
	})
	if err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	if updated.PageSize != 50 || !updated.EnableWAL || updated.MaxQueryRows != 100000 {
		t.Fatalf("保存后设置错误: %+v", updated)
	}

	// 越界值回落默认
	updated, err = s.UpdateSettings(domain.Settings{PageSize: 5, QueryTimeoutMs: 10})
	if err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	if updated.PageSize != domain.DefaultSettings().PageSize {
		t.Errorf("非法 PageSize 应回落: %+v", updated)
	}
	if updated.EnableWAL {
		t.Errorf("未提供的 EnableWAL 应为 false: %+v", updated)
	}
}

func TestSettingsPersist(t *testing.T) {
	dir := t.TempDir()
	s1 := &Store{dir: dir}
	if _, err := s1.UpdateSettings(domain.Settings{PageSize: 200}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	s2 := &Store{dir: dir}
	if got := s2.Settings().PageSize; got != 200 {
		t.Fatalf("重新加载设置失败: %d", got)
	}
}

// 加固点实证：配置文件是先截断再写，写到一半断电/崩溃会留下空文件或半截 JSON；
// 下次启动解析失败后静默回落默认值，用户的设置就这样无声丢失。
func TestSettingsCorruptFileQuarantined(t *testing.T) {
	dir := t.TempDir()
	const broken = `{"pageSize": 200, "queryTimeoutMs":`
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, recentFile), []byte(`[{"path": "a.db"`), 0o644); err != nil {
		t.Fatal(err)
	}

	got := (&Store{dir: dir}).Settings()
	if got != domain.DefaultSettings() {
		t.Fatalf("损坏的配置应回落默认值: %+v", got)
	}
	if recent := (&Store{dir: dir}).Recent(); len(recent) != 0 {
		t.Fatalf("损坏的最近列表应回落为空: %+v", recent)
	}
	// 坏文件挪到一旁保留（不是删掉），原位置不再留着每次启动都解析失败的东西
	for name, want := range map[string]string{settingsFile: broken, recentFile: `[{"path": "a.db"`} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s 损坏后应被移走: err=%v", name, err)
		}
		data, err := os.ReadFile(filepath.Join(dir, name+".corrupt"))
		if err != nil || string(data) != want {
			t.Errorf("%s 的损坏副本应原样保留: %q err=%v", name, data, err)
		}
	}
}

// 保存必须原子：写入失败时旧文件原封不动，也不残留临时文件；内存里的设置不跟着变。
func TestSettingsWriteIsAtomic(t *testing.T) {
	dir := t.TempDir()
	s := &Store{dir: dir}
	if _, err := s.UpdateSettings(domain.Settings{PageSize: 300}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	path := filepath.Join(dir, settingsFile)
	only := func() []string {
		entries, _ := filepath.Glob(filepath.Join(dir, "*"))
		return entries
	}
	if entries := only(); len(entries) != 1 || entries[0] != path {
		t.Fatalf("保存后目录里应只有 %s: %v", settingsFile, entries)
	}

	// 目标文件被占用（不共享删除）时改名会失败，等价于写到一半没能落盘
	if runtime.GOOS != "windows" {
		t.Skip("用文件共享模式模拟改名失败，只在 Windows 上成立")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got, err := s.UpdateSettings(domain.Settings{PageSize: 400}); err == nil {
		t.Fatalf("目标被占用时保存应报错: %+v", got)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), `"pageSize": 300`) {
		t.Errorf("保存失败后旧文件应原封不动: %s", data)
	}
	if entries := only(); len(entries) != 1 || entries[0] != path {
		t.Errorf("保存失败后不应残留临时文件: %v", entries)
	}
	if got := s.Settings().PageSize; got != 300 {
		t.Errorf("保存失败后内存里的设置不应改变: %+v", s.Settings())
	}
}

func TestRecent(t *testing.T) {
	s := newTestStore(t)

	a := filepath.Join(t.TempDir(), "a.db")
	b := filepath.Join(t.TempDir(), "b.db")

	s.AddRecent(a)
	s.AddRecent(b)
	s.AddRecent(a) // 去重并前置

	list := s.Recent()
	if len(list) != 2 || list[0].Path != a || list[1].Path != b {
		t.Fatalf("最近列表顺序错误: %+v", list)
	}

	s.RemoveRecent(b)
	list = s.Recent()
	if len(list) != 1 || list[0].Path != a {
		t.Fatalf("删除最近记录失败: %+v", list)
	}

	s.ClearRecent()
	if got := s.Recent(); len(got) != 0 {
		t.Fatalf("清空失败: %+v", got)
	}
}

func TestRecentCap(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()
	for i := 0; i < 15; i++ {
		s.AddRecent(filepath.Join(dir, fmt.Sprintf("f%d.db", i)))
	}
	if got := len(s.Recent()); got != maxRecentItems {
		t.Fatalf("最近列表应截断到 %d: %d", maxRecentItems, got)
	}
}

func TestNewUsesUserConfigDir(t *testing.T) {
	if _, err := New(); err != nil {
		t.Fatalf("New 失败: %v", err)
	}
}
