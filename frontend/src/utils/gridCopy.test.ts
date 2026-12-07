import { describe, expect, it } from "vitest";
import { cellCopyText, rowsToTsv, tsvField } from "./gridCopy";

// 体验优化 4：网格的 Ctrl+C / Ctrl+Shift+C 复制。
describe("cellCopyText", () => {
  it("普通值按显示文本复制，NULL 是空串", () => {
    expect(cellCopyText("abc")).toBe("abc");
    expect(cellCopyText(42)).toBe("42");
    expect(cellCopyText(1.5)).toBe("1.5");
    expect(cellCopyText(true)).toBe("true");
    expect(cellCopyText(null)).toBe("");
    expect(cellCopyText(undefined)).toBe("");
  });

  it("BLOB 复制成占位符，不复制 Base64", () => {
    expect(cellCopyText({ __kind: "blob", size: 2048, b64: "AAAA" })).toBe("[BLOB 2.0 KB]");
  });

  it("大整数按字符串、截断文本只有拿到的部分", () => {
    expect(cellCopyText({ __kind: "bigint", str: "9223372036854775807" })).toBe("9223372036854775807");
    expect(cellCopyText({ __kind: "text-truncated", size: 9999, truncated: true, value: "前 64" })).toBe("前 64");
  });

  it("多行文本原样保留换行", () => {
    expect(cellCopyText("a\nb")).toBe("a\nb");
  });
});

describe("tsvField", () => {
  it("不含特殊字符的值原样输出", () => {
    expect(tsvField("abc")).toBe("abc");
    expect(tsvField("")).toBe("");
    expect(tsvField("a,b")).toBe("a,b");
  });

  it("含制表符/换行/引号时加引号，内部引号翻倍", () => {
    expect(tsvField("a\tb")).toBe('"a\tb"');
    expect(tsvField("a\nb")).toBe('"a\nb"');
    expect(tsvField('say "hi"')).toBe('"say ""hi"""');
  });
});

describe("rowsToTsv", () => {
  it("带表头的 TSV，行列对齐，短行补空", () => {
    const out = rowsToTsv(["id", "note"], [[1, "a\tb"], [2, null], [3]]);
    expect(out).toBe('id\tnote\n1\t"a\tb"\n2\t\n3\t');
  });

  it("没有行时只有表头；null 行集也安全", () => {
    expect(rowsToTsv(["a", "b"], [])).toBe("a\tb");
    expect(rowsToTsv(["a", "b"], null)).toBe("a\tb");
    expect(rowsToTsv([], [])).toBe("");
  });
});
