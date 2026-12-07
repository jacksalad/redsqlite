package repository

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// touchDB 建一个空文件：Open 只接受已存在的文件。
func touchDB(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
}

// 体验优化 2：导出用的读连接。WAL 库给一个独立的只读连接——导出期间主连接照常可用；
// 回滚日志模式的可写库仍用主连接本身（独立读连接会让主连接的写入等到 busy_timeout 超时）。
func TestExportConn(t *testing.T) {
	s := NewStore()
	defer s.Close() // 先于 TempDir 的清理执行，否则库文件还开着删不掉

	walPath := filepath.Join(t.TempDir(), "wal.db")
	touchDB(t, walPath)
	walInfo, err := s.Open(walPath, true, false)
	if err != nil {
		t.Fatalf("打开 WAL 库失败: %v", err)
	}
	mainDB, _ := s.DB(walInfo.ConnID)
	reader, release, err := s.ExportConn(walInfo.ConnID)
	if err != nil {
		t.Fatalf("ExportConn: %v", err)
	}
	if reader == mainDB {
		release()
		t.Fatalf("WAL 库应给独立的读连接")
	}
	// 导出连接的结果集没读完也没关（导出还在读）时，主连接照常查询
	rows, err := reader.Query(`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 2000) SELECT x FROM c`)
	if err != nil {
		release()
		t.Fatalf("导出连接查询失败: %v", err)
	}
	if !rows.Next() {
		release()
		t.Fatalf("导出连接应能读到数据: %v", rows.Err())
	}
	done := make(chan error, 1)
	go func() {
		var n int
		done <- mainDB.QueryRow(`SELECT 42`).Scan(&n)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("导出期间主连接应可用: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("导出期间主连接被阻塞")
	}
	rows.Close()
	release()

	// 回滚日志模式的可写库：仍返回主连接
	rollPath := filepath.Join(t.TempDir(), "roll.db")
	touchDB(t, rollPath)
	rollInfo, err := s.Open(rollPath, false, false)
	if err != nil {
		t.Fatalf("打开回滚日志库失败: %v", err)
	}
	rollDB, _ := s.DB(rollInfo.ConnID)
	reader2, release2, err := s.ExportConn(rollInfo.ConnID)
	if err != nil {
		t.Fatalf("ExportConn: %v", err)
	}
	defer release2()
	if reader2 != rollDB {
		t.Errorf("回滚日志模式的可写库应沿用主连接")
	}

	// 只读库也给独立读连接（主连接只读，不存在写入被读阻塞的问题）
	roPath := filepath.Join(t.TempDir(), "ro.db")
	touchDB(t, roPath)
	roInfo, err := s.Open(roPath, false, true)
	if err != nil {
		t.Fatalf("只读打开失败: %v", err)
	}
	roDB, _ := s.DB(roInfo.ConnID)
	reader3, release3, err := s.ExportConn(roInfo.ConnID)
	if err != nil {
		t.Fatalf("ExportConn: %v", err)
	}
	defer release3()
	if reader3 == roDB {
		t.Errorf("只读库应给独立的读连接")
	}

	if _, _, err := s.ExportConn("nope"); err == nil {
		t.Errorf("连接不存在应报错")
	}
}
