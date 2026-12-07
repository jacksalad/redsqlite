package services

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFileServiceRoundtrip(t *testing.T) {
	svc := NewFileService()
	dir := t.TempDir()

	// 写入 -> 读回
	path := filepath.Join(dir, "blob.bin")
	if err := svc.WriteFileBase64(path, "M2EyK3c9PQ=="); err != nil { // "3a2+w==" 的 Base64 再编码
		t.Fatalf("写入失败: %v", err)
	}
	content, err := svc.ReadFileBase64(path)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if content.Size != 7 {
		t.Errorf("大小错误: %d", content.Size)
	}

	// 目录自动创建
	nested := filepath.Join(dir, "a", "b", "c.bin")
	if err := svc.WriteFileBase64(nested, ""); err != nil {
		t.Fatalf("嵌套目录写入失败: %v", err)
	}
	if content, err := svc.ReadFileBase64(nested); err != nil || content.Size != 0 {
		t.Errorf("空文件读取错误: %+v %v", content, err)
	}

	// 空路径 / 目录路径 / 不存在的文件
	if err := svc.WriteFileBase64("  ", "QUJD"); err == nil {
		t.Error("空保存路径应报错")
	}
	if _, err := svc.ReadFileBase64("  "); err == nil {
		t.Error("空读取路径应报错")
	}
	if _, err := svc.ReadFileBase64(dir); err == nil {
		t.Error("目录路径应报错")
	}
	if _, err := svc.ReadFileBase64(filepath.Join(dir, "nope.bin")); err == nil {
		t.Error("不存在的文件应报错")
	}

	// 非法 Base64
	if err := svc.WriteFileBase64(filepath.Join(dir, "bad.bin"), "!!!"); err == nil {
		t.Error("非法 Base64 应报错")
	}

	// 覆盖已有文件：换成新内容，目录里不留临时文件
	over := filepath.Join(dir, "over.bin")
	if err := os.WriteFile(over, []byte("old content that is longer"), 0o644); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
	if err := svc.WriteFileBase64(over, "bmV3"); err != nil {
		t.Fatalf("覆盖失败: %v", err)
	}
	if data, err := os.ReadFile(over); err != nil || string(data) != "new" {
		t.Errorf("覆盖后应是新内容，得到 %q err=%v", data, err)
	}

	// 目标文件被别的程序占着、替换不了：原文件必须原样保留，也不留半截文件或临时文件
	if runtime.GOOS != "windows" {
		t.Skip("以下用例依赖 Windows 的文件共享语义")
	}
	locked := filepath.Join(dir, "locked.bin")
	if err := os.WriteFile(locked, []byte("keep me"), 0o644); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
	handle, err := os.Open(locked)
	if err != nil {
		t.Fatalf("打开文件失败: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	if err := svc.WriteFileBase64(locked, "Y2hhbmdlZA=="); err == nil {
		t.Error("目标被占用时写入应失败")
	}
	if data, err := os.ReadFile(locked); err != nil || string(data) != "keep me" {
		t.Errorf("写入失败时原文件不应改动，得到 %q err=%v", data, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录失败: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Errorf("不应留下临时文件: %s", e.Name())
		}
	}
}
