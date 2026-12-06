package logging

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolateConfigDir 把应用配置目录指到临时目录（appdata 经 os.UserConfigDir 定位），
// 测试不得读写真实的 %APPDATA%。返回日志文件的预期路径。
func isolateConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	return filepath.Join(dir, "RedSQLite", "logs", logFileName)
}

func TestSetupWritesLogFile(t *testing.T) {
	logPath := isolateConfigDir(t)
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })

	closer, err := Setup("test-version")
	if err != nil {
		t.Fatalf("日志初始化失败: %v", err)
	}
	slog.Info("audit-marker-line")
	closer()

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("日志文件未创建: %v", err)
	}
	text := string(data)
	for _, want := range []string{"RedSQLite 启动", "version=test-version", "audit-marker-line", "RedSQLite 退出"} {
		if !strings.Contains(text, want) {
			t.Errorf("日志文件缺少 %q:\n%s", want, text)
		}
	}
}

// brokenWriter 模拟 windowsgui 构建（无控制台）下句柄无效的 stdout。
type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) {
	return 0, errors.New("write /dev/stdout: The handle is invalid")
}

// 回归：io.MultiWriter 遇到第一个 writer 写失败就返回，裸 stdout 排在前面时
// 正式包（双击启动）的日志文件一行都写不进去。控制台输出必须对写失败免疫。
func TestSinkSurvivesBrokenConsole(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "redsqlite-*.log")
	if err != nil {
		t.Fatalf("创建日志文件失败: %v", err)
	}
	defer func() {
		f.Close()
		os.Remove(f.Name())
	}()

	handler := slog.New(slog.NewTextHandler(newSink(f, brokenWriter{}), nil))
	handler.Info("still-reaches-file")

	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatalf("读取日志文件失败: %v", err)
	}
	if !strings.Contains(string(data), "still-reaches-file") {
		t.Errorf("控制台不可写时日志文件仍应收到内容，实际: %q", data)
	}
}

// 对照：裸 io.MultiWriter(控制台, 文件) 在同样条件下确实会丢掉日志
// （newSink 的存在理由；若标准库语义变了，这里会先失败）。
func TestRawMultiWriterLosesLineOnBrokenConsole(t *testing.T) {
	var buf bytes.Buffer
	if _, err := io.MultiWriter(brokenWriter{}, &buf).Write([]byte("lost")); err == nil || buf.Len() != 0 {
		t.Errorf("预期 io.MultiWriter 短路且文件为空，实际 err=%v buf=%q", err, buf.String())
	}
}
