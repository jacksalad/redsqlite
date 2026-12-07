/** 对象树"展开看字段"的判定逻辑（体验优化 5）。 */

/**
 * 还缺字段数据的展开对象。
 * 展开时按需取；结构刷新会把字段缓存清空（表可能被改过），靠这个函数找出还展开着的对象补取一次，
 * 否则它们会永远停在"加载字段中…"。缓存里有记录就算数——取失败的对象记成 null，不反复重试。
 */
export function pendingColumnNames(
  expanded: Record<string, boolean | undefined>,
  columns: Record<string, unknown>,
): string[] {
  return Object.keys(expanded).filter((name) => expanded[name] && !(name in columns));
}
