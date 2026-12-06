import { describe, expect, it } from "vitest";
import { cellInputValue, hasTextAffinity, parseCellValue } from "./cellInput";

// 回归：单元格编辑与新增行曾把"数字样式"的文本一律转成 number 再回传，
// TEXT 列里的 "01234" 经 SQLite 转回文本后变成 "1234"（前导零丢失）、"1.50" 变成 "1.5"。
// TEXT 亲和性的列必须原样回传。
describe("hasTextAffinity", () => {
  it("类型名含 CHAR / CLOB / TEXT 的是 TEXT 亲和性", () => {
    for (const ty of ["TEXT", "text", "VARCHAR(20)", "CHAR(8)", "NVARCHAR(10)", "CLOB"]) {
      expect(hasTextAffinity(ty), ty).toBe(true);
    }
  });

  it("其余类型与未声明类型都不是", () => {
    for (const ty of [undefined, "", "INTEGER", "INT", "BIGINT", "REAL", "NUMERIC", "BLOB", "DATETIME", "INTEXT"]) {
      expect(hasTextAffinity(ty), String(ty)).toBe(false);
    }
  });
});

describe("parseCellValue", () => {
  it("TEXT 亲和性的列原样回传：前导零、小数尾随零、空白都保留", () => {
    expect(parseCellValue("01234", "TEXT", false)).toBe("01234");
    expect(parseCellValue("01234", "VARCHAR(20)", false)).toBe("01234");
    expect(parseCellValue("1.50", "CHAR(8)", false)).toBe("1.50");
    expect(parseCellValue("-007", "NVARCHAR(10)", false)).toBe("-007");
    expect(parseCellValue(" 12 ", "text", false)).toBe(" 12 ");
  });

  it("非 TEXT 列按字面样式转数字", () => {
    expect(parseCellValue("123", "INTEGER", false)).toBe(123);
    expect(parseCellValue("-45", "BIGINT", false)).toBe(-45);
    expect(parseCellValue("1.5", "REAL", false)).toBe(1.5);
    expect(parseCellValue("1.5e3", "NUMERIC", false)).toBe(1500);
  });

  it("未声明类型（BLOB 亲和性）与 BLOB 列保持旧行为：数字样式转数字", () => {
    expect(parseCellValue("123", undefined, false)).toBe(123);
    expect(parseCellValue("123", "", false)).toBe(123);
    expect(parseCellValue("123", "BLOB", false)).toBe(123);
  });

  it("超出 JS 安全整数范围的整数以字符串回传，不丢精度", () => {
    expect(parseCellValue("9007199254740993", "INTEGER", false)).toBe("9007199254740993");
    expect(parseCellValue("-9007199254740993", undefined, false)).toBe("-9007199254740993");
  });

  it("非数字样式的文本不变", () => {
    expect(parseCellValue("abc", "INTEGER", false)).toBe("abc");
    expect(parseCellValue("12abc", "REAL", false)).toBe("12abc");
    expect(parseCellValue("", "TEXT", false)).toBe("");
  });

  it("NULL 开关优先于一切解析", () => {
    expect(parseCellValue("0123", "TEXT", true)).toBeNull();
    expect(parseCellValue("123", "INTEGER", true)).toBeNull();
  });
});

// 新增行表单：TEXT 列保留首尾空白原样入库；其余列先去掉首尾空白再识别字面量。
describe("cellInputValue", () => {
  it("TEXT 列不裁剪空白", () => {
    expect(cellInputValue("  padded  ", "TEXT")).toBe("  padded  ");
    expect(cellInputValue(" 0123 ", "VARCHAR(10)")).toBe(" 0123 ");
  });

  it("非 TEXT 列裁剪空白后按字面样式解析", () => {
    expect(cellInputValue(" 123 ", "INTEGER")).toBe(123);
    expect(cellInputValue(" 1.5 ", "REAL")).toBe(1.5);
    expect(cellInputValue(" 123 ", undefined)).toBe(123);
  });
});
