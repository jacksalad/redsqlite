import { beforeEach, describe, expect, it, vi } from "vitest";
import { useConnectionsStore } from "./connectionsStore";
import { useTabsStore } from "./tabsStore";

const apiState = vi.hoisted(() => ({
  openDatabase: vi.fn(),
  closeDatabase: vi.fn(),
  getSchema: vi.fn(),
  listRecent: vi.fn(),
}));

vi.mock("../api", () => ({
  openDatabase: apiState.openDatabase,
  closeDatabase: apiState.closeDatabase,
  getSchema: apiState.getSchema,
  listRecent: apiState.listRecent,
  pickDatabaseFile: vi.fn(),
}));

// 回归：连接的激活与 Tab 的焦点是两个 store。open/close 只改连接的 activeId、不碰 Tab 焦点时，
// 内容区会继续显示上一个连接的页面（不变量 9：Tab 只显示当前激活连接的）。
describe("connectionsStore 与 Tab 焦点", () => {
  const open = async (path: string) => useConnectionsStore.getState().open(path);
  const openTable = (connId: string, name: string) => useTabsStore.getState().openTable(connId, name);
  const idOf = (connId: string, name: string) =>
    useTabsStore.getState().tabs.find((t) => t.connId === connId && t.table === name)!.id;

  beforeEach(() => {
    useConnectionsStore.setState({ conns: [], activeId: null, recent: [], opening: false });
    useTabsStore.setState({ tabs: [], activeId: null });
    vi.clearAllMocks();
    apiState.openDatabase.mockImplementation(async (path: string) => ({
      connId: path,
      fileName: path,
      reused: false,
      readOnly: false,
    }));
    apiState.getSchema.mockResolvedValue({ tables: [], views: [], indexes: [], triggers: [] });
    apiState.listRecent.mockResolvedValue([]);
    apiState.closeDatabase.mockResolvedValue(undefined);
  });

  it("打开新库：内容区不再停留在上一个库的 Tab 上", async () => {
    await open("one.db");
    openTable("one.db", "t");
    await open("two.db");
    expect(useConnectionsStore.getState().activeId).toBe("two.db");
    expect(useTabsStore.getState().activeId).toBeNull();
  });

  it("再次打开已打开的库：把 Tab 焦点切到它的 Tab 上", async () => {
    await open("one.db");
    openTable("one.db", "t");
    await open("two.db");
    openTable("two.db", "u");
    apiState.openDatabase.mockResolvedValue({ connId: "one.db", fileName: "one.db", reused: true, readOnly: false });
    await open("one.db");
    expect(useConnectionsStore.getState().activeId).toBe("one.db");
    expect(useTabsStore.getState().activeId).toBe(idOf("one.db", "t"));
  });

  it("关闭连接：焦点落在接替连接的 Tab 上", async () => {
    await open("c1.db");
    openTable("c1.db", "a");
    await open("c2.db");
    openTable("c2.db", "b");
    await open("c3.db"); // 新库没有 Tab，焦点置空
    await useConnectionsStore.getState().close("c3.db");
    expect(useConnectionsStore.getState().conns.map((c) => c.id)).toEqual(["c1.db", "c2.db"]);
    expect(useConnectionsStore.getState().activeId).toBe("c2.db");
    expect(useTabsStore.getState().activeId).toBe(idOf("c2.db", "b"));
  });

  it("关闭的连接不是当前激活连接：Tab 焦点不动", async () => {
    await open("c1.db");
    openTable("c1.db", "a");
    await open("c2.db");
    openTable("c2.db", "b");
    useConnectionsStore.getState().activate("c1.db");
    await useConnectionsStore.getState().close("c2.db");
    expect(useConnectionsStore.getState().activeId).toBe("c1.db");
    expect(useTabsStore.getState().activeId).toBe(idOf("c1.db", "a"));
  });
});
