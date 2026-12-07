import type { Tab } from "../types";

/**
 * 内容区当前该显示哪个 Tab：激活的 Tab 必须属于激活的连接（不变量 9）。
 * 连接与 Tab 的激活分属两个 store，切换连接的中间态里激活 Tab 可能还属于上一个库，
 * 这时不显示任何 Tab（内容区给出空状态提示），而不是把另一个库的页面顶出来。
 */
export function visibleTabId(tabs: Tab[], activeId: string | null, activeConnId: string | null): string | null {
  if (activeId === null || activeConnId === null) return null;
  return tabs.some((t) => t.id === activeId && t.connId === activeConnId) ? activeId : null;
}
