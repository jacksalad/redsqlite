import { describe, expect, it } from "vitest";
import type { SqlSpan } from "../types";
import { statementAt } from "./sqlTarget";

// 体验优化 1：Ctrl+Enter 执行光标所在的语句。语句前面的空白与注释归它自己，
// 所以光标落在本条结束之前就算在这条里；两条语句之间按"隔没隔着换行"划分。
describe("statementAt", () => {
  // 下标：SELECT 1; 0-8 | \n 9 | -- note 10-16 | \n 17 | SELECT 2; 18-26
  const text = "SELECT 1;\n-- note\nSELECT 2;";
  const spans: SqlSpan[] = [
    { start: 0, end: 9 }, // SELECT 1;
    { start: 10, end: 27 }, // 前导注释归后面这条
  ];

  it("光标在语句里或紧挨结束分号之前：本条", () => {
    expect(statementAt(spans, 0, text)).toEqual(spans[0]);
    expect(statementAt(spans, 8, text)).toEqual(spans[0]);
    expect(statementAt(spans, 18, text)).toEqual(spans[1]);
    expect(statementAt(spans, 26, text)).toEqual(spans[1]);
  });

  // 回归：GUI 冒烟时点在一行末尾（分号后面）执行的是下一条语句
  it("停在同一行的结束分号之后：仍是这一行的语句", () => {
    expect(statementAt(spans, 9, text)).toEqual(spans[0]);
    const oneLine = "SELECT 1; SELECT 2;";
    const two: SqlSpan[] = [
      { start: 0, end: 9 },
      { start: 10, end: 19 },
    ];
    expect(statementAt(two, 9, oneLine)).toEqual(two[0]);
  });

  it("分号之后隔着换行（空行、下一行的前导注释）：归下一条", () => {
    expect(statementAt(spans, 10, text)).toEqual(spans[1]);
    expect(statementAt(spans, 16, text)).toEqual(spans[1]);
    const blank = "SELECT 1;\n\nSELECT 2;";
    const two: SqlSpan[] = [
      { start: 0, end: 9 },
      { start: 11, end: 20 },
    ];
    expect(statementAt(two, 10, blank)).toEqual(two[1]); // 光标在空行上
  });

  it("最后一条的结束分号之后：取最后一条", () => {
    expect(statementAt(spans, 27, text)).toEqual(spans[1]);
    expect(statementAt(spans, 40, text)).toEqual(spans[1]);
  });

  it("没有语句时返回 null", () => {
    expect(statementAt([], 0, "")).toBeNull();
  });
});
