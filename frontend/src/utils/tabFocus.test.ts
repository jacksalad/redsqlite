import { describe, expect, it } from "vitest";
import type { Tab } from "../types";
import { visibleTabId } from "./tabFocus";

// 回归：内容区只认 Tab 的 activeId，不看它属于哪个连接。连接与 Tab 的激活分属两个 store，
// 切换连接的中间态（或哪条路径漏了 focusConn）里激活 Tab 可能还属于上一个库，
// 这时必须显示空状态，不能把另一个库的页面顶出来。
describe("visibleTabId", () => {
  const tab = (id: string, connId: string): Tab => ({ id, connId, kind: "table", title: id, table: id });
  const tabs = [tab("t1", "c1"), tab("t2", "c2")];

  it("激活 Tab 属于激活连接时显示它", () => {
    expect(visibleTabId(tabs, "t2", "c2")).toBe("t2");
  });

  it("激活 Tab 属于别的连接时不显示", () => {
    expect(visibleTabId(tabs, "t1", "c2")).toBeNull();
  });

  it("没有激活的 Tab 或连接时不显示", () => {
    expect(visibleTabId(tabs, null, "c1")).toBeNull();
    expect(visibleTabId(tabs, "t1", null)).toBeNull();
    expect(visibleTabId([], null, null)).toBeNull();
  });
});
