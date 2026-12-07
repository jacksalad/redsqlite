import { beforeEach, describe, expect, it } from "vitest";
import { useTabsStore } from "./tabsStore";

// 回归：Tab 焦点只能落在当前激活连接的 Tab 上（不变量 9）。此前接替的 Tab 取"剩余 Tab 的
// 最后一个"，不看归属连接：关掉当前连接唯一的 Tab 后，内容区显示的是另一个库的页面，
// 而标签栏按激活连接过滤后是空的，用户既看不出这是哪个库的页面，也切不走。
describe("tabsStore 的 Tab 归属", () => {
  const open = (connId: string, name: string) => useTabsStore.getState().openTable(connId, name);
  const idOf = (connId: string, name: string) =>
    useTabsStore.getState().tabs.find((t) => t.connId === connId && t.table === name)!.id;

  beforeEach(() => {
    useTabsStore.setState({ tabs: [], activeId: null });
  });

  it("关闭当前连接的最后一个 Tab：焦点置空，不落到其他连接的 Tab 上", () => {
    open("c1", "a");
    open("c2", "b"); // 焦点在 c2/b
    useTabsStore.getState().closeTab(idOf("c2", "b"));
    expect(useTabsStore.getState().tabs.map((t) => t.id)).toEqual([idOf("c1", "a")]);
    expect(useTabsStore.getState().activeId).toBeNull();
  });

  it("关闭当前 Tab 后接替同连接的 Tab", () => {
    open("c1", "a");
    open("c1", "b");
    useTabsStore.getState().closeTab(idOf("c1", "b"));
    expect(useTabsStore.getState().activeId).toBe(idOf("c1", "a"));
  });

  it("删除表：接替的 Tab 限定在该表所在的连接", () => {
    open("c1", "a");
    open("c1", "b");
    open("c2", "x");
    useTabsStore.getState().activate(idOf("c1", "b"));
    useTabsStore.getState().closeTableTabs("c1", "b");
    expect(useTabsStore.getState().activeId).toBe(idOf("c1", "a"));
  });

  it("关闭连接：当前 Tab 被清掉时在指定的接替连接名下挑", () => {
    open("c3", "z");
    open("c1", "a");
    open("c2", "m"); // 焦点在 c2/m
    useTabsStore.getState().closeConnTabs("c2", "c3");
    expect(useTabsStore.getState().tabs.map((t) => t.id)).toEqual([idOf("c3", "z"), idOf("c1", "a")]);
    expect(useTabsStore.getState().activeId).toBe(idOf("c3", "z"));
  });

  it("关闭的连接不是焦点所在时，当前 Tab 不动", () => {
    open("c1", "a");
    open("c2", "b");
    useTabsStore.getState().activate(idOf("c1", "a"));
    useTabsStore.getState().closeConnTabs("c2", "c1");
    expect(useTabsStore.getState().activeId).toBe(idOf("c1", "a"));
  });

  it("focusConn：切到该连接最近的 Tab，没有则置空", () => {
    open("c1", "a");
    open("c2", "b");
    useTabsStore.getState().focusConn("c1");
    expect(useTabsStore.getState().activeId).toBe(idOf("c1", "a"));
    useTabsStore.getState().focusConn("c9");
    expect(useTabsStore.getState().activeId).toBeNull();
  });
});

// 体验优化 10：会话恢复时按草稿重建 SQL 页签。
describe("tabsStore 的 SQL 页签", () => {
  beforeEach(() => {
    useTabsStore.setState({ tabs: [], activeId: null });
  });

  it("restoreSqlTabs 按草稿重建页签，标题与内容原样，当前页签不变", () => {
    useTabsStore.getState().openTable("c1", "a");
    const before = useTabsStore.getState().activeId;
    const ids = useTabsStore.getState().restoreSqlTabs([
      { connId: "c1", title: "查询 1", sql: "SELECT 1;" },
      { connId: "c2", title: "查询 3", sql: "SELECT 2;" },
    ]);
    const tabs = useTabsStore.getState().tabs;
    expect(tabs.slice(1).map((t) => [t.kind, t.connId, t.title, t.sql])).toEqual([
      ["sql", "c1", "查询 1", "SELECT 1;"],
      ["sql", "c2", "查询 3", "SELECT 2;"],
    ]);
    expect(tabs.slice(1).map((t) => t.id)).toEqual(ids);
    expect(new Set(ids).size).toBe(2);
    expect(useTabsStore.getState().activeId).toBe(before);
  });

  it("restoreSqlTabs 传空列表时什么都不加", () => {
    useTabsStore.getState().openTable("c1", "a");
    expect(useTabsStore.getState().restoreSqlTabs([])).toEqual([]);
    expect(useTabsStore.getState().tabs).toHaveLength(1);
  });

  it("新建查询页签的编号取最大值 + 1：关掉再新建不会重名", () => {
    const newSql = useTabsStore.getState().newSqlTab;
    newSql("c1"); // 查询 1
    newSql("c1"); // 查询 2
    newSql("c1"); // 查询 3
    const tabs = useTabsStore.getState().tabs;
    // 关掉第 2 个，再关掉第 3 个：只剩"查询 1"，此时按个数编号会得到"查询 2"没问题，
    // 但 [查询 2, 查询 3] 的情形按个数会得到第二个"查询 3"
    useTabsStore.getState().closeTab(tabs[0].id);
    newSql("c1");
    const titles = useTabsStore.getState().tabs.map((t) => t.title);
    expect(titles).toEqual(["查询 2", "查询 3", "查询 4"]);
    expect(new Set(titles).size).toBe(3);
  });
});
