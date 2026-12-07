import { describe, expect, it } from "vitest";
import { pendingColumnNames } from "./treeColumns";

describe("pendingColumnNames", () => {
  it("展开着的对象还没有字段数据时需要取", () => {
    expect(pendingColumnNames({ users: true }, {})).toEqual(["users"]);
  });

  it("收起的不取，哪怕缓存是空的", () => {
    expect(pendingColumnNames({ users: false, logs: false }, {})).toEqual([]);
    expect(pendingColumnNames({}, {})).toEqual([]);
  });

  it("缓存里已有的不重复取", () => {
    expect(pendingColumnNames({ users: true, logs: true }, { users: [{ name: "id" }] })).toEqual(["logs"]);
  });

  it("回归：结构刷新清空缓存后，展开着的对象要重新取——否则永远停在加载中", () => {
    const expanded = { users: true, logs: true, big: false };
    expect(pendingColumnNames(expanded, { users: [], logs: [] })).toEqual([]);
    expect(pendingColumnNames(expanded, {})).toEqual(["users", "logs"]);
  });

  it("取失败的对象记成 null：算有记录，不反复重试", () => {
    expect(pendingColumnNames({ users: true }, { users: null })).toEqual([]);
  });
});
