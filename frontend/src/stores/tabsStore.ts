import { create } from "zustand";
import type { Tab, TabKind } from "../types";

/** 会话里存下的一条 SQL 页签草稿（utils/session 负责与连接路径对应）。 */
export interface SqlDraft {
  connId: string;
  title: string;
  sql: string;
}

interface TabsState {
  tabs: Tab[];
  activeId: string | null;

  openTable: (connId: string, name: string) => void;
  openStructure: (connId: string, name: string) => void;
  newSqlTab: (connId: string) => void;
  /** 会话恢复（体验优化 10）：按草稿重建 SQL 页签（标题与内容原样），不改变当前页签；返回新页签的 id。 */
  restoreSqlTabs: (entries: SqlDraft[]) => string[];
  activate: (id: string) => void;
  closeTab: (id: string) => void;
  /** 连接激活时把 Tab 焦点切到该连接最近的 Tab（无则置空）。 */
  focusConn: (connId: string) => void;
  /** 更新某个 Tab 的 SQL 文本（仅 sql 类型）。 */
  setTabSql: (id: string, sql: string) => void;
  /** 表重命名后同步相关 Tab（V2.0 结构编辑联动；限定连接，避免跨库同名表误改）。 */
  renameTableTabs: (connId: string, oldName: string, newName: string) => void;
  /** 表删除后关闭相关 Tab。 */
  closeTableTabs: (connId: string, name: string) => void;
  /** 连接关闭后清理其全部 Tab（V2.1）。fallbackConnId 是此后激活的连接：当前 Tab 被清掉时在它名下挑一个接替。 */
  closeConnTabs: (connId: string, fallbackConnId?: string) => void;
}

let nextSeq = 1;

function findExisting(tabs: Tab[], connId: string, kind: TabKind, table?: string): Tab | undefined {
  return tabs.find((t) => t.connId === connId && t.kind === kind && t.table === table);
}

function dropTabs(tabs: Tab[], activeId: string | null, keep: (t: Tab) => boolean, connId?: string) {
  const rest = tabs.filter(keep);
  if (activeId !== null && rest.some((t) => t.id === activeId)) {
    return { tabs: rest, activeId };
  }
  // 当前 Tab 被清掉时，只在 connId 名下挑最近的 Tab 接替：接替的必须属于当前激活的连接
  // （不变量 9），否则内容区显示的是另一个库的页面，而标签栏按激活连接过滤后是空的
  const siblings = connId ? rest.filter((t) => t.connId === connId) : [];
  return { tabs: rest, activeId: siblings.length > 0 ? siblings[siblings.length - 1].id : null };
}

export const useTabsStore = create<TabsState>((set, get) => ({
  tabs: [],
  activeId: null,

  openTable: (connId, name) => {
    const existing = findExisting(get().tabs, connId, "table", name);
    if (existing) {
      set({ activeId: existing.id });
      return;
    }
    const tab: Tab = {
      id: `table-${connId}-${name}-${nextSeq++}`,
      connId,
      kind: "table",
      title: name,
      table: name,
    };
    set((s) => ({ tabs: [...s.tabs, tab], activeId: tab.id }));
  },

  openStructure: (connId, name) => {
    const existing = findExisting(get().tabs, connId, "structure", name);
    if (existing) {
      set({ activeId: existing.id });
      return;
    }
    const tab: Tab = {
      id: `struct-${connId}-${name}-${nextSeq++}`,
      connId,
      kind: "structure",
      title: `${name} · 结构`,
      table: name,
    };
    set((s) => ({ tabs: [...s.tabs, tab], activeId: tab.id }));
  },

  newSqlTab: (connId) => {
    // 编号取现有最大值 + 1 而不是个数 + 1：关掉中间的页签再新建会得到重名的"查询 N"
    const n =
      get().tabs.reduce((max, t) => {
        if (t.connId !== connId || t.kind !== "sql") return max;
        return Math.max(max, Number(/^查询 (\d+)$/.exec(t.title)?.[1] ?? 0));
      }, 0) + 1;
    const tab: Tab = {
      id: `sql-${connId}-${nextSeq++}`,
      connId,
      kind: "sql",
      title: `查询 ${n}`,
      sql: "",
    };
    set((s) => ({ tabs: [...s.tabs, tab], activeId: tab.id }));
  },

  restoreSqlTabs: (entries) => {
    const created: Tab[] = entries.map((e) => ({
      id: `sql-${e.connId}-${nextSeq++}`,
      connId: e.connId,
      kind: "sql",
      title: e.title,
      sql: e.sql,
    }));
    if (created.length > 0) {
      set((s) => ({ tabs: [...s.tabs, ...created] }));
    }
    return created.map((t) => t.id);
  },

  activate: (id) => set({ activeId: id }),

  closeTab: (id) => {
    const connId = get().tabs.find((t) => t.id === id)?.connId;
    set((s) => dropTabs(s.tabs, s.activeId, (t) => t.id !== id, connId));
  },

  focusConn: (connId) =>
    set((s) => {
      const active = s.tabs.find((t) => t.id === s.activeId);
      if (active && active.connId === connId) return {};
      const last = [...s.tabs].reverse().find((t) => t.connId === connId);
      return { activeId: last ? last.id : null };
    }),

  setTabSql: (id, sql) =>
    set((s) => ({ tabs: s.tabs.map((t) => (t.id === id ? { ...t, sql } : t)) })),

  renameTableTabs: (connId, oldName, newName) =>
    set((s) => ({
      tabs: s.tabs.map((t) =>
        t.connId === connId && t.table === oldName
          ? { ...t, table: newName, title: t.kind === "structure" ? `${newName} · 结构` : newName }
          : t,
      ),
    })),

  closeTableTabs: (connId, name) =>
    set((s) => dropTabs(s.tabs, s.activeId, (t) => !(t.connId === connId && t.table === name), connId)),

  closeConnTabs: (connId, fallbackConnId) =>
    set((s) => dropTabs(s.tabs, s.activeId, (t) => t.connId !== connId, fallbackConnId)),
}));
