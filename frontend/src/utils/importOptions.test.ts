import { describe, expect, it } from "vitest";
import {
  CUSTOM_DELIM,
  baseTableName,
  describeDelim,
  describeEncoding,
  resolveDelim,
  validateNewTable,
} from "./importOptions";

// 体验优化 3：导入向导的编码/分隔符选项与"导入到新表"的前端校验。
describe("describeEncoding / describeDelim", () => {
  it("把后端报告的编码名转成界面文案", () => {
    expect(describeEncoding("gbk")).toBe("GBK");
    expect(describeEncoding("utf-8")).toBe("UTF-8");
    expect(describeEncoding("utf-16le")).toBe("UTF-16（小端）");
    expect(describeEncoding("utf-16be")).toBe("UTF-16（大端）");
    expect(describeEncoding("")).toBe("");
  });

  it("不可见的分隔符显示成名字", () => {
    expect(describeDelim("\t")).toBe("Tab");
    expect(describeDelim(" ")).toBe("空格");
    expect(describeDelim(";")).toBe(";");
    expect(describeDelim("")).toBe("");
  });
});

describe("resolveDelim", () => {
  it("预设项原样透传，自动识别是空串", () => {
    expect(resolveDelim("", "")).toEqual({ delim: "", error: "" });
    expect(resolveDelim(",", "")).toEqual({ delim: ",", error: "" });
    expect(resolveDelim("\t", "")).toEqual({ delim: "\t", error: "" });
  });

  it("其他：取单字符输入框的值", () => {
    expect(resolveDelim(CUSTOM_DELIM, " # ")).toEqual({ delim: "#", error: "" });
    // 多码元的字符也算一个
    expect(resolveDelim(CUSTOM_DELIM, "😀")).toEqual({ delim: "😀", error: "" });
  });

  it("其他：多字符、空、与 CSV 语法冲突的字符都报错", () => {
    expect(resolveDelim(CUSTOM_DELIM, "ab").error).not.toBe("");
    expect(resolveDelim(CUSTOM_DELIM, "  ").error).not.toBe("");
    expect(resolveDelim(CUSTOM_DELIM, '"').error).not.toBe("");
    expect(resolveDelim(CUSTOM_DELIM, "\n").error).not.toBe("");
    for (const bad of ["ab", "  ", '"', "\n"]) {
      expect(resolveDelim(CUSTOM_DELIM, bad).delim).toBe("");
    }
  });
});

describe("baseTableName", () => {
  it("去掉扩展名与路径，按新建名字的规则净化", () => {
    expect(baseTableName("C:\\data\\2024 sales.xlsx")).toBe("2024 sales");
    expect(baseTableName("/tmp/订单-明细.csv")).toBe("订单-明细");
    expect(baseTableName("C:\\data\\销售数据(最终版).csv")).toBe("销售数据_最终版");
    expect(baseTableName("a+b=c.tsv")).toBe("a_b_c");
    expect(baseTableName("(x).db")).toBe("x");
    // 本来就以下划线开头的名字不被误删
    expect(baseTableName("_backup.csv")).toBe("_backup");
    // 没有扩展名、或点号在目录里
    expect(baseTableName("C:\\dir.v2\\name")).toBe("name");
  });
});

describe("validateNewTable", () => {
  const ok = [
    { name: "id", type: "INTEGER" },
    { name: "note", type: "TEXT" },
  ];

  it("合法的新表定义通过", () => {
    expect(validateNewTable("orders", ok)).toBe("");
  });

  it("表名为空、没有列、列名为空、列名重复、类型为空都拦下", () => {
    expect(validateNewTable("  ", ok)).not.toBe("");
    expect(validateNewTable("orders", [])).not.toBe("");
    expect(validateNewTable("orders", [{ name: " ", type: "TEXT" }])).not.toBe("");
    expect(validateNewTable("orders", [{ name: "a", type: "TEXT" }, { name: " a ", type: "TEXT" }])).not.toBe("");
    expect(validateNewTable("orders", [{ name: "a", type: "" }])).not.toBe("");
  });
});
