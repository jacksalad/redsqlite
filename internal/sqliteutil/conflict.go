package sqliteutil

import "regexp"

// 事务可见化：写入语句的冲突处理是 ROLLBACK 时（INSERT OR ROLLBACK INTO … / UPDATE OR ROLLBACK …），
// 违反约束会连事务一起回滚。驱动的报错原文与普通约束冲突完全相同，后端要靠语句本身判断
// 事务还在不在（见 services.QueryService.trackTx）。合法的只有这两种位置（实测）：
// DELETE OR ROLLBACK、REPLACE OR ROLLBACK、旧式的 ON CONFLICT ROLLBACK 都是语法错误。
var leadingOrRollbackRe = regexp.MustCompile(`(?i)^(?:INSERT|UPDATE)\s+OR\s+ROLLBACK\b`)

// RollsBackOnConflict 判断写入语句的冲突处理是否为 ROLLBACK。只认紧跟 INSERT/UPDATE 的
// "OR ROLLBACK"；列名叫 rollback、表达式里的 OR 都不算。
func RollsBackOnConflict(sql string) bool {
	return leadingOrRollbackRe.MatchString(skipCte(Normalize(sql)))
}
