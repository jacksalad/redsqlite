package repository

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

// 体验优化 7：单元格查看器要能读到长文本的全文（列表里只有预览）。

func TestGetCellText(t *testing.T) {
	store, conn := newTestStore(t)
	db, _ := store.DB(conn)
	if _, err := db.Exec(`CREATE TABLE docs (id INTEGER PRIMARY KEY, body TEXT, n INTEGER)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	// 多字节文本：字符数明显少于字节数，按字符数判上限会低估
	long := strings.Repeat("汉字ab\n", 20000)
	if _, err := db.Exec(`INSERT INTO docs VALUES (1, ?, 42), (2, NULL, 1), (3, '', 1)`, long); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO docs VALUES (4, x'00FF', 1)`); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO docs VALUES (5, ?, 1)`, strings.Repeat("a", 32<<20+1)); err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	repo := NewDataRepository(store, conn)
	ctx := context.Background()

	// 全文按 UTF-8 字节原样返回
	content, err := repo.GetCellText(ctx, "docs", map[string]any{"id": float64(1)}, "body")
	if err != nil {
		t.Fatalf("GetCellText 失败: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(content.B64)
	if err != nil {
		t.Fatalf("返回的不是合法 Base64: %v", err)
	}
	if string(raw) != long {
		t.Errorf("全文内容不一致：长度 %d，期望 %d", len(raw), len(long))
	}
	if content.Size != int64(len(long)) {
		t.Errorf("Size 应是字节数 %d，得到 %d", len(long), content.Size)
	}

	// 空字符串合法
	if content, err = repo.GetCellText(ctx, "docs", map[string]any{"id": float64(3)}, "body"); err != nil || content.Size != 0 || content.B64 != "" {
		t.Errorf("空字符串应返回空内容: %+v err=%v", content, err)
	}

	// NULL
	if _, err := repo.GetCellText(ctx, "docs", map[string]any{"id": float64(2)}, "body"); err == nil || !strings.Contains(err.Error(), "NULL") {
		t.Errorf("NULL 单元格应报错，得到 %v", err)
	}
	// 其他存储类型（整数、BLOB）不是文本
	if _, err := repo.GetCellText(ctx, "docs", map[string]any{"id": float64(1)}, "n"); err == nil || !strings.Contains(err.Error(), "不是文本") {
		t.Errorf("整数单元格应报「不是文本」，得到 %v", err)
	}
	if _, err := repo.GetCellText(ctx, "docs", map[string]any{"id": float64(4)}, "body"); err == nil || !strings.Contains(err.Error(), "不是文本") {
		t.Errorf("BLOB 单元格应报「不是文本」，得到 %v", err)
	}
	// 超过上限
	if _, err := repo.GetCellText(ctx, "docs", map[string]any{"id": float64(5)}, "body"); err == nil || !strings.Contains(err.Error(), "超过") {
		t.Errorf("超过 32 MB 的文本应报错，得到 %v", err)
	}
	// 行键与列名的校验和 GetCellBlob 一致
	if _, err := repo.GetCellText(ctx, "docs", map[string]any{"id": float64(99)}, "body"); err == nil {
		t.Error("不存在的行应报错")
	}
	if _, err := repo.GetCellText(ctx, "docs", map[string]any{"id": float64(1), "n": 1}, "body"); err == nil {
		t.Error("多传行键应报错")
	}
	if _, err := repo.GetCellText(ctx, "docs", map[string]any{"id": float64(1)}, `bad"col`); err == nil {
		t.Error("非法列名应报错")
	}
}
