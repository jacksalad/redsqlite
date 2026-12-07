package sqliteutil

import "testing"

// 事务可见化：写入语句的冲突处理是 ROLLBACK 时，违反约束会连事务一起回滚，
// 后端据此纠正"是否在事务里"的推算——驱动的报错原文与普通约束冲突完全相同，看不出来。
func TestRollsBackOnConflict(t *testing.T) {
	yes := []string{
		"INSERT OR ROLLBACK INTO t (id) VALUES (1)",
		"insert or rollback into t values (1)",
		"UPDATE OR ROLLBACK t SET a = 1 WHERE id = 1",
		"WITH c AS (SELECT 1 AS id) UPDATE OR ROLLBACK t SET a = 2",
		"WITH c AS (SELECT 3 AS id) INSERT OR ROLLBACK INTO t (id) SELECT id FROM c",
		"INSERT OR ROLLBACK INTO t (id) VALUES (1) RETURNING id",
		"  -- 注释\nINSERT OR ROLLBACK INTO t VALUES (1)",
	}
	for _, sql := range yes {
		if !RollsBackOnConflict(sql) {
			t.Errorf("应识别为冲突时回滚: %s", sql)
		}
	}
	no := []string{
		"INSERT INTO t (id) VALUES (1)",
		"INSERT OR IGNORE INTO t (id) VALUES (1)",
		"INSERT OR REPLACE INTO t (id) VALUES (1)",
		"REPLACE INTO t (id) VALUES (1)",
		"UPDATE t SET a = 1",
		"INSERT INTO t (id) VALUES (1) ON CONFLICT(id) DO UPDATE SET a = excluded.a",
		// 列名叫 rollback / 表达式里的 OR：不是冲突子句
		"UPDATE t SET x = 1 OR rollback",
		"UPDATE t SET x = a OR rollback = 1",
		"INSERT INTO t (or, rollback) VALUES (1, 2)",
		"INSERT INTO t (s) VALUES ('INSERT OR ROLLBACK INTO x')",
		"UPDATE t SET s = 'INSERT OR ROLLBACK INTO x'",
		"SELECT 1",
		"DELETE FROM t",
		"BEGIN",
	}
	for _, sql := range no {
		if RollsBackOnConflict(sql) {
			t.Errorf("不应识别为冲突时回滚: %s", sql)
		}
	}
}
