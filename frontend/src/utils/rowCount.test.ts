import { describe, expect, it } from "vitest";
import { FilterOp } from "../types";
import { countKeyOf, shouldRecount } from "./rowCount";

// 回归：表数据页每次取数后都重新 COUNT(*)。带筛选的 COUNT 是全表扫描，会占住连接拖慢
// 后续操作；只翻页/改排序时筛选没变、行数不会变，应沿用已有统计。
describe("shouldRecount", () => {
  it("筛选没变且有统计结果时不重复统计", () => {
    const key = countKeyOf("abc", []);
    expect(shouldRecount(key, key, true)).toBe(false);
  });

  it("还没有统计结果、筛选变了、或显式要求（写操作/刷新）时统计", () => {
    expect(shouldRecount(null, countKeyOf("", []), true)).toBe(true);
    expect(shouldRecount(countKeyOf("", []), countKeyOf("", []), false)).toBe(true);
    expect(shouldRecount(countKeyOf("a", []), countKeyOf("b", []), true)).toBe(true);
    expect(shouldRecount(countKeyOf("", []), countKeyOf("", []), true, true)).toBe(true);
  });

  it("有统计在途时重新发起：这次取数已经把它打断了", () => {
    // 后端把在途统计一律视为过期，取数请求一到就中断；此时沿用「已有总数」会让页脚
    // 停在「行数统计中…」（旧统计失败清空总数，却没有新统计接上）
    const key = countKeyOf("", []);
    expect(shouldRecount(key, key, true, false, true)).toBe(true);
    expect(shouldRecount(key, key, false, false, true)).toBe(true);
    expect(shouldRecount(key, key, true, false, false)).toBe(false);
  });

  it("快速过滤与结构化筛选的内容都参与比较", () => {
    const cond = [{ column: "x", op: FilterOp.FilterEq, value: "1", value2: "" }];
    expect(countKeyOf("a", cond)).not.toBe(countKeyOf("a", []));
    expect(countKeyOf("a", cond)).not.toBe(countKeyOf("b", cond));
    expect(countKeyOf("a", cond)).toBe(countKeyOf("a", [{ ...cond[0] }]));
    expect(countKeyOf("", null)).toBe(countKeyOf("", undefined));
  });
});
