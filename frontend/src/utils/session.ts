import * as api from "../api";
import type { Session, SessionDB, SessionTab, Tab } from "../types";
import { useConnectionsStore, type Connection } from "../stores/connectionsStore";
import { useSettingsStore } from "../stores/settingsStore";
import { useTabsStore } from "../stores/tabsStore";
import { isOpenPath } from "./openFiles";

/**
 * 工作现场的保存与恢复（体验优化 10）：上次打开着哪些库、哪个是激活的、SQL 页签里
 * 写了一半的语句。现场由后端存成 session.json（原子写入），前端在连接或页签变化后
 * 保存（App 里的防抖自动保存），启动时在打开启动参数里的文件之前先恢复。
 * 只恢复 SQL 页签：表数据页没有"写到一半"的内容，重新点开即可。
 */

/** 路径比较兜一层大小写：现场与连接上的路径是同一个来源（Go 的绝对路径），正常情况下相等。 */
export function samePath(a: string, b: string): boolean {
  return a === b || a.toLowerCase() === b.toLowerCase();
}

export interface SessionState {
  conns: Connection[];
  activeConnId: string | null;
  tabs: Tab[];
  activeTabId: string | null;
}

/** 由当前状态生成要保存的现场。没写过内容的 SQL 页签不算草稿——恢复出一排空编辑器没有意义。 */
export function buildSession(state: SessionState): Session {
  const open: SessionDB[] = state.conns.map((c) => ({
    path: c.info.path,
    // 以只读方式打开的库恢复时保持只读，不能悄悄变成可写
    readOnly: Boolean(c.info.readOnly),
  }));
  const pathOf = new Map(state.conns.map((c) => [c.id, c.info.path]));
  const drafts: SessionTab[] = [];
  for (const tab of state.tabs) {
    const path = pathOf.get(tab.connId);
    const sql = tab.sql ?? "";
    if (tab.kind !== "sql" || !path || !sql.trim()) continue;
    drafts.push({ path, title: tab.title, sql, active: tab.id === state.activeTabId });
  }
  const active = state.conns.find((c) => c.id === state.activeConnId)?.info.path ?? "";
  return { open, active, tabs: drafts };
}

/**
 * 恢复上次的工作现场：按原顺序重新打开各个库（只读的仍按只读），重建 SQL 页签草稿，
 * 回到上次的激活连接与当前页签。打不开的库（被移走、损坏）跳过——连接 store 已经提示过，
 * 现场稍后会被自动保存覆盖，下次不再尝试。设置里关掉恢复时什么都不做。
 */
export async function restoreSession(): Promise<void> {
  if (useSettingsStore.getState().settings.disableSessionRestore) return;
  let session: Session;
  try {
    session = await api.loadSession();
  } catch {
    return; // 读不到现场就不恢复；它不是关键数据，不值得弹错误
  }
  const open = (session.open ?? []).filter((db) => db.path);
  if (open.length === 0) return;

  const connsState = useConnectionsStore.getState();
  for (const db of open) {
    if (isOpenPath(db.path) || connsState.conns.some((c) => samePath(c.info.path, db.path))) continue;
    await connsState.open(db.path, db.readOnly);
  }

  // 打开过程中 store 已被替换过，重新取当前状态（上面的 connsState 是打开前的快照）
  const conns = useConnectionsStore.getState().conns;
  // 只重建所属库这次也打开了（或本来就已打开）的草稿；打不开的库的草稿丢弃。
  // 记下草稿的序号：后面要按"上次当前的页签"找回对应的新页签
  const drafts = session.tabs ?? [];
  const entries: { connId: string; title: string; sql: string; draft: number }[] = [];
  drafts.forEach((d, i) => {
    const conn = conns.find((c) => samePath(c.info.path, d.path));
    if (conn) entries.push({ connId: conn.id, title: d.title || "查询", sql: d.sql, draft: i });
  });
  const ids = useTabsStore.getState().restoreSqlTabs(
    entries.map((e) => ({ connId: e.connId, title: e.title, sql: e.sql })),
  );

  const activeConn = conns.find((c) => samePath(c.info.path, session.active ?? ""));
  if (activeConn) connsState.activate(activeConn.id);

  // 上次的当前页签是 SQL 页签时回到它。它必须属于现在的激活连接（不变量 9）：
  // 上次的激活库这次没打开时，停在接替连接自己的页签上
  const nowActive = useConnectionsStore.getState().activeId;
  const activeIdx = drafts.findIndex((d) => d.active);
  const entryIdx = entries.findIndex((e) => e.draft === activeIdx);
  if (entryIdx >= 0 && entries[entryIdx].connId === nowActive) {
    useTabsStore.getState().activate(ids[entryIdx]);
  } else if (nowActive) {
    // 没有可回到的页签（上次当前的是表数据页，或它随打不开的库一起没了）：
    // 定位到激活连接最近的页签，内容区不至于停在空状态
    useTabsStore.getState().focusConn(nowActive);
  }
}
