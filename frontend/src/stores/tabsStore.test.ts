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
