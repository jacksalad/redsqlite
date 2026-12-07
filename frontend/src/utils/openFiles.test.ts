import { beforeEach, describe, expect, it, vi } from "vitest";
import { Events } from "@wailsio/runtime";

const apiState = vi.hoisted(() => ({
  openDatabase: vi.fn(),
  getSchema: vi.fn(),
  listRecent: vi.fn(),
  takeOpenFiles: vi.fn(),
}));

vi.mock("../api", () => ({
  openDatabase: apiState.openDatabase,
  getSchema: apiState.getSchema,
  listRecent: apiState.listRecent,
  takeOpenFiles: apiState.takeOpenFiles,
  pickDatabaseFile: vi.fn(),
}));

vi.mock("@wailsio/runtime", () => ({ Events: { On: vi.fn() } }));

import { useConnectionsStore } from "../stores/connectionsStore";
import { useToastStore } from "../stores/toastStore";
import { baseName, drainOpenFiles, isOpenPath, watchOpenFiles } from "./openFiles";
import { NOTICE_EVENT, OPEN_FILES_EVENT } from "./constants";

const infoOf = (path: string) => ({ connId: path, path, fileName: baseName(path), reused: false, readOnly: false });

describe("外部触发的打开（启动参数 / 第二个实例 / 拖放）", () => {
  beforeEach(() => {
    useConnectionsStore.setState({ conns: [], activeId: null, recent: [], opening: false });
    useToastStore.setState({ toasts: [] });
    vi.clearAllMocks();
    apiState.openDatabase.mockImplementation(async (path: string) => infoOf(path));
    apiState.getSchema.mockResolvedValue({ tables: [], views: [], indexes: [], triggers: [] });
    apiState.listRecent.mockResolvedValue([]);
    apiState.takeOpenFiles.mockResolvedValue([]);
  });

  it("baseName 取最后一段，两种分隔符都认", () => {
    expect(baseName("C:\\data\\a.db")).toBe("a.db");
    expect(baseName("/home/me/b.sqlite3")).toBe("b.sqlite3");
    expect(baseName("c.db")).toBe("c.db");
    expect(baseName("")).toBe("");
  });

  it("取走队列里的文件并按顺序逐个打开，新打开的给提示", async () => {
    apiState.takeOpenFiles.mockResolvedValue(["C:\\d\\a.db", "C:\\d\\b.db"]);
    await drainOpenFiles();
    expect(useConnectionsStore.getState().conns.map((c) => c.id)).toEqual(["C:\\d\\a.db", "C:\\d\\b.db"]);
    expect(useConnectionsStore.getState().activeId).toBe("C:\\d\\b.db");
    expect(useToastStore.getState().toasts.map((t) => t.message)).toEqual(["已打开 a.db", "已打开 b.db"]);
    expect(isOpenPath("C:\\d\\a.db")).toBe(true);
    expect(isOpenPath("C:\\d\\zzz.db")).toBe(false);
  });

  it("某个文件打不开不耽误后面的", async () => {
    apiState.takeOpenFiles.mockResolvedValue(["C:\\d\\bad.db", "C:\\d\\good.db"]);
    apiState.openDatabase.mockImplementation(async (path: string) => {
      if (path.endsWith("bad.db")) throw new Error("不是有效的 SQLite 数据库文件");
      return infoOf(path);
    });
    await drainOpenFiles();
    expect(useConnectionsStore.getState().conns.map((c) => c.id)).toEqual(["C:\\d\\good.db"]);
    const kinds = useToastStore.getState().toasts.map((t) => t.kind);
    expect(kinds).toEqual(["error", "info"]);
  });

  it("已经在应用里打开的文件再收到一次：切换过去，不再提示已打开", async () => {
    apiState.takeOpenFiles.mockResolvedValue(["C:\\d\\a.db"]);
    await drainOpenFiles();
    useToastStore.setState({ toasts: [] });
    apiState.openDatabase.mockImplementation(async (path: string) => ({ ...infoOf(path), reused: true }));
    apiState.takeOpenFiles.mockResolvedValue(["C:\\d\\a.db"]);
    await drainOpenFiles();
    expect(useConnectionsStore.getState().conns).toHaveLength(1);
    expect(useToastStore.getState().toasts.map((t) => t.message)).toEqual(["该数据库已打开，已切换到对应标签页"]);
  });

  it("队列是空的就什么都不做", async () => {
    await drainOpenFiles();
    expect(apiState.openDatabase).not.toHaveBeenCalled();
    expect(useToastStore.getState().toasts).toEqual([]);
  });

  it("watchOpenFiles 只订阅一次；启动时先恢复工作现场再取走登记的文件，之后事件到来再取一次", async () => {
    // 体验优化 10：恢复排在第一批文件之前，启动参数里的文件加在恢复出来的连接之后
    const order: string[] = [];
    apiState.openDatabase.mockImplementation(async (path: string) => {
      order.push(`open:${path}`);
      return infoOf(path);
    });
    const restore = vi.fn(async () => {
      order.push("restore");
    });
    apiState.takeOpenFiles.mockResolvedValueOnce(["C:\\d\\startup.db"]);
    void watchOpenFiles(restore);
    void watchOpenFiles(restore);
    await vi.waitFor(() => expect(useConnectionsStore.getState().conns).toHaveLength(1));
    expect(order).toEqual(["restore", "open:C:\\d\\startup.db"]);
    expect(restore).toHaveBeenCalledTimes(1);
    expect(useConnectionsStore.getState().activeId).toBe("C:\\d\\startup.db");
    expect(Events.On).toHaveBeenCalledTimes(2); // 待打开文件 + 后端提示，各订阅一次
    expect(Events.On).toHaveBeenCalledWith(OPEN_FILES_EVENT, expect.any(Function));

    // 拖放 / 第二个实例：Go 侧登记后发事件，前端收到事件才来取
    apiState.takeOpenFiles.mockResolvedValueOnce(["C:\\d\\dropped.db"]);
    vi.mocked(Events.On).mock.calls[0][1]({ name: OPEN_FILES_EVENT, data: 1, sender: "" });
    await vi.waitFor(() => expect(useConnectionsStore.getState().conns).toHaveLength(2));
    expect(apiState.takeOpenFiles).toHaveBeenCalledTimes(2);

    // 拖进来的不是数据库文件：后端经提示事件给一句话，前端弹出来
    const notice = vi.mocked(Events.On).mock.calls.find((c) => c[0] === NOTICE_EVENT);
    expect(notice).toBeDefined();
    useToastStore.setState({ toasts: [] });
    notice![1]({ name: NOTICE_EVENT, data: "拖进来的不是 SQLite 数据库文件，无法打开", sender: "" });
    notice![1]({ name: NOTICE_EVENT, data: "   ", sender: "" });
    expect(useToastStore.getState().toasts.map((t) => t.message)).toEqual([
      "拖进来的不是 SQLite 数据库文件，无法打开",
    ]);
  });

  it("恢复工作现场的步骤失败：提示出来，启动参数里的文件照常打开", async () => {
    // 订阅状态是模块级的，另起一个干净的模块实例（store 也随之是新实例，从它那边取）
    vi.resetModules();
    const fresh = await import("./openFiles");
    const freshConns = await import("../stores/connectionsStore");
    const freshToast = await import("../stores/toastStore");
    apiState.takeOpenFiles.mockResolvedValueOnce(["C:\\d\\startup.db"]);
    await fresh.watchOpenFiles(async () => {
      throw new Error("恢复现场时出错");
    });
    expect(freshConns.useConnectionsStore.getState().conns.map((c) => c.id)).toEqual(["C:\\d\\startup.db"]);
    expect(freshToast.useToastStore.getState().toasts.map((t) => t.message)).toContain("恢复现场时出错");
  });
});
