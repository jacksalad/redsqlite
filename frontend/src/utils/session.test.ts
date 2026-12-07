import { beforeEach, describe, expect, it, vi } from "vitest";
import type { DatabaseInfo, Session, Tab } from "../types";

const apiState = vi.hoisted(() => ({
  loadSession: vi.fn(),
  openDatabase: vi.fn(),
  getSchema: vi.fn(),
  listRecent: vi.fn(),
}));

vi.mock("../api", () => ({
  loadSession: apiState.loadSession,
  openDatabase: apiState.openDatabase,
  getSchema: apiState.getSchema,
  listRecent: apiState.listRecent,
  pickDatabaseFile: vi.fn(),
}));

vi.mock("@wailsio/runtime", () => ({ Events: { On: vi.fn() } }));

import { useConnectionsStore } from "../stores/connectionsStore";
import { useSettingsStore } from "../stores/settingsStore";
import { useTabsStore } from "../stores/tabsStore";
import { buildSession, restoreSession, samePath } from "./session";

const A = "C:\\d\\a.db";
const B = "C:\\d\\b.db";
const infoOf = (path: string, readOnly = false): DatabaseInfo =>
  ({
    connId: path,
    path,
    fileName: path.split("\\").pop(),
    reused: false,
    readOnly,
  }) as DatabaseInfo;

const sqlTab = (id: string, connId: string, title: string, sql?: string): Tab => ({
  id,
  connId,
  kind: "sql",
  title,
  sql,
});

describe("buildSession", () => {
  const conns = [
    { id: "c1", info: infoOf(A), schema: null, inTransaction: false },
    { id: "c2", info: { ...infoOf(B), readOnly: true }, schema: null, inTransaction: false },
  ];

  it("记下打开的库（含只读标记）、激活的库、有内容的 SQL 页签草稿与当前页签", () => {
    const session = buildSession({
      conns,
      activeConnId: "c2",
      tabs: [
        { id: "t1", connId: "c1", kind: "table", title: "users", table: "users" },
        sqlTab("s1", "c1", "查询 1", "SELECT 1;\n"),
        sqlTab("s2", "c2", "查询 2", "  "), // 没写内容：不算草稿
        sqlTab("s3", "c2", "查询 3", "SELECT 'b';"),
      ],
      activeTabId: "s3",
    });
    expect(session.open).toEqual([
      { path: A, readOnly: false },
      { path: B, readOnly: true },
    ]);
    expect(session.active).toBe(B);
    expect(session.tabs).toEqual([
      { path: A, title: "查询 1", sql: "SELECT 1;\n", active: false },
      { path: B, title: "查询 3", sql: "SELECT 'b';", active: true },
    ]);
  });

  it("当前页签不是 SQL 页签时没有带 active 的草稿；没有连接时是空现场", () => {
    const session = buildSession({
      conns,
      activeConnId: "c1",
      tabs: [sqlTab("s1", "c1", "查询 1", "SELECT 1;"), { id: "t", connId: "c1", kind: "table", title: "u", table: "u" }],
      activeTabId: "t",
    });
    expect(session.tabs).toEqual([{ path: A, title: "查询 1", sql: "SELECT 1;", active: false }]);
    expect(buildSession({ conns: [], activeConnId: null, tabs: [], activeTabId: null })).toEqual({
      open: [],
      active: "",
      tabs: [],
    });
  });
});

describe("restoreSession", () => {
  beforeEach(() => {
    useConnectionsStore.setState({ conns: [], activeId: null, recent: [], opening: false });
    useTabsStore.setState({ tabs: [], activeId: null });
    useSettingsStore.setState({ settings: { ...useSettingsStore.getState().settings, disableSessionRestore: false } });
    vi.clearAllMocks();
    apiState.openDatabase.mockImplementation(async (path: string, readOnly: boolean) => infoOf(path, readOnly));
    apiState.getSchema.mockResolvedValue({ tables: [], views: [], indexes: [], triggers: [] });
    apiState.listRecent.mockResolvedValue([]);
    apiState.loadSession.mockResolvedValue({ open: null, tabs: null } satisfies Session);
  });

  it("没有现场时什么都不打开", async () => {
    await restoreSession();
    expect(apiState.openDatabase).not.toHaveBeenCalled();
  });

  it("按原顺序重新打开各个库（只读的仍只读），重建 SQL 页签，回到上次的激活库与当前页签", async () => {
    apiState.loadSession.mockResolvedValue({
      open: [{ path: A }, { path: B, readOnly: true }],
      active: B,
      tabs: [
        { path: A, title: "查询 1", sql: "SELECT 'a1';" },
        { path: B, title: "查询 1", sql: "SELECT 'b1';" },
        { path: B, title: "查询 2", sql: "SELECT 'b2';", active: true },
      ],
    } satisfies Session);
    await restoreSession();

    const conns = useConnectionsStore.getState().conns;
    expect(conns.map((c) => c.info.path)).toEqual([A, B]);
    expect(conns[1].info.readOnly).toBe(true);
    expect(apiState.openDatabase).toHaveBeenNthCalledWith(2, B, true);
    expect(useConnectionsStore.getState().activeId).toBe(B);

    const tabs = useTabsStore.getState().tabs;
    expect(tabs.map((t) => [t.connId, t.title, t.sql])).toEqual([
      [A, "查询 1", "SELECT 'a1';"],
      [B, "查询 1", "SELECT 'b1';"],
      [B, "查询 2", "SELECT 'b2';"],
    ]);
    expect(useTabsStore.getState().activeId).toBe(tabs[2].id);
  });

  it("打不开的库跳过：其余照常恢复，它的草稿丢弃，页签焦点不落到别的连接上", async () => {
    apiState.loadSession.mockResolvedValue({
      open: [{ path: A }, { path: "C:\\d\\gone.db" }],
      active: "C:\\d\\gone.db",
      tabs: [
        { path: A, title: "查询 1", sql: "SELECT 'a';" },
        { path: "C:\\d\\gone.db", title: "查询 1", sql: "SELECT 'gone';", active: true },
      ],
    } satisfies Session);
    apiState.openDatabase.mockImplementation(async (path: string) => {
      if (path.endsWith("gone.db")) throw new Error("文件不存在");
      return infoOf(path);
    });
    await restoreSession();

    const conns = useConnectionsStore.getState().conns;
    expect(conns.map((c) => c.info.path)).toEqual([A]);
    expect(useConnectionsStore.getState().activeId).toBe(A);
    const tabs = useTabsStore.getState().tabs;
    expect(tabs.map((t) => t.sql)).toEqual(["SELECT 'a';"]);
    // 上次的当前页签随它的库一起没了：焦点停在本连接最近（最后）的页签上
    expect(useTabsStore.getState().activeId).toBe(tabs[0].id);
  });

  it("上次的激活库这次没打开时，不把它的页签顶成当前页签（不变量 9）", async () => {
    apiState.loadSession.mockResolvedValue({
      open: [{ path: A }, { path: B }],
      active: B,
      tabs: [{ path: B, title: "查询 1", sql: "SELECT 'b';", active: true }],
    } satisfies Session);
    apiState.openDatabase.mockImplementation(async (path: string) => {
      if (path === B) throw new Error("文件不存在");
      return infoOf(path);
    });
    await restoreSession();
    expect(useConnectionsStore.getState().activeId).toBe(A);
    expect(useTabsStore.getState().tabs).toEqual([]);
    expect(useTabsStore.getState().activeId).toBeNull();
  });

  it("设置里关掉恢复时什么都不做", async () => {
    useSettingsStore.setState({
      settings: { ...useSettingsStore.getState().settings, disableSessionRestore: true },
    });
    apiState.loadSession.mockResolvedValue({ open: [{ path: A }] } satisfies Session);
    await restoreSession();
    expect(apiState.loadSession).not.toHaveBeenCalled();
    expect(apiState.openDatabase).not.toHaveBeenCalled();
  });

  it("读现场失败时静默放弃", async () => {
    apiState.loadSession.mockRejectedValue(new Error("boom"));
    await restoreSession();
    expect(apiState.openDatabase).not.toHaveBeenCalled();
  });
});

describe("samePath", () => {
  it("完全相同或只差大小写视为同一路径", () => {
    expect(samePath(A, A)).toBe(true);
    expect(samePath("C:\\D\\A.DB", A)).toBe(true);
    expect(samePath(A, B)).toBe(false);
  });
});
