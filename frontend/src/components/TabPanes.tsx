import type { ReactNode } from "react";

/**
 * Tab 保活容器：所有 Tab 常驻挂载、只显示激活的那个（P1-4）。
 * 切换 Tab 不再卸载页面——页码、筛选、滚动位置、选中行与查询结果都保留，
 * 关闭 Tab 时才卸载。包装层平时是 display: contents（不产生盒子，页面仍是
 * .content 的直接 flex 子项），隐藏时整体 display: none。
 * 没有可见 Tab 时（还没有 Tab，或激活的连接下没有 Tab）显示空状态提示。
 */
export function TabPanes<T extends { id: string }>({
  items,
  activeId,
  render,
}: {
  items: T[];
  activeId: string | null;
  /** 渲染单个 Tab 的内容；active 为 false 表示该 Tab 当前隐藏。 */
  render: (item: T, active: boolean) => ReactNode;
}) {
  const hasActive = activeId !== null && items.some((item) => item.id === activeId);
  return (
    <>
      {!hasActive && <div className="empty-tab-state">从左侧选择一个表，或点击「新建查询」</div>}
      {items.map((item) => {
        const active = item.id === activeId;
        return (
          <div
            key={item.id}
            className={active ? "tab-pane" : "tab-pane hidden"}
            aria-hidden={active ? undefined : true}
          >
            {render(item, active)}
          </div>
        );
      })}
    </>
  );
}
