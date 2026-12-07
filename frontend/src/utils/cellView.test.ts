import { describe, expect, it } from "vitest";
import {
  bytesToText,
  checkJson,
  decodeBase64,
  hexDump,
  hexLineCount,
  looksLikeText,
  textExtension,
} from "./cellView";

const encoder = new TextEncoder();

describe("cellView：单元格查看器的纯逻辑", () => {
  it("Base64 解码得到原始字节，再解成文本（含多字节）", () => {
    const text = "hello 汉字\n{\"a\":1}";
    const bytes = encoder.encode(text);
    const b64 = btoa(String.fromCharCode(...bytes));
    expect(Array.from(decodeBase64(b64))).toEqual(Array.from(bytes));
    expect(bytesToText(decodeBase64(b64))).toBe(text);
    expect(decodeBase64("")).toEqual(new Uint8Array(0));
  });

  it("looksLikeText：UTF-8 文本是文本，含 NUL 或非法 UTF-8 的不是", () => {
    expect(looksLikeText(encoder.encode("普通文本 {}"))).toBe(true);
    expect(looksLikeText(new Uint8Array(0))).toBe(true);
    expect(looksLikeText(new Uint8Array([0x50, 0x4b, 0x00, 0x01]))).toBe(false); // NUL
    expect(looksLikeText(new Uint8Array([0xff, 0xd8, 0xff, 0xe0, 0x10]))).toBe(false); // JPEG 头
  });

  it("looksLikeText：抽样末尾正好截在多字节字符中间不算非法", () => {
    // 全角空格占 3 字节，8192 不是 3 的倍数，第 8192 字节一定落在某个字符中间
    const bytes = encoder.encode("　".repeat(6000));
    expect(bytes.length).toBeGreaterThan(8192);
    expect(looksLikeText(bytes)).toBe(true);
  });

  it("hexDump：16 字节一行，带偏移与可打印字符，末行不足 16 字节时补空位", () => {
    const bytes = encoder.encode("0123456789abcdef");
    const lines = hexDump(bytes, 0, 10);
    expect(lines).toHaveLength(1);
    expect(lines[0].offset).toBe("00000000");
    expect(lines[0].hex).toBe("30 31 32 33 34 35 36 37  38 39 61 62 63 64 65 66");
    expect(lines[0].ascii).toBe("0123456789abcdef");

    const partial = hexDump(new Uint8Array([0x00, 0x41, 0x7f, 0xff]), 0, 10);
    expect(partial[0].hex.startsWith("00 41 7f ff")).toBe(true);
    expect(partial[0].hex.length).toBe(lines[0].hex.length); // 与满行等宽，列才对得齐
    expect(partial[0].hex.trimEnd()).toBe("00 41 7f ff");
    expect(partial[0].ascii).toBe("·A··");
    // 按行窗口取：第 2 行起
    expect(hexDump(bytes, 1, 10)).toEqual([]);
    const long = new Uint8Array(40);
    expect(hexLineCount(long)).toBe(3);
    expect(hexDump(long, 1, 1)).toHaveLength(1);
    expect(hexDump(long, 1, 1)[0].offset).toBe("00000010");
  });

  it("checkJson：JSON 给出美化版本，不是 JSON 或太大时说明原因", () => {
    expect(checkJson('{"a":[1,2],"b":null}')).toEqual({ kind: "pretty", text: '{\n  "a": [\n    1,\n    2\n  ],\n  "b": null\n}' });
    expect(checkJson("  [1, 2]")).toEqual({ kind: "pretty", text: "[\n  1,\n  2\n]" });
    expect(checkJson("{not json}")).toEqual({ kind: "none" });
    expect(checkJson("plain text")).toEqual({ kind: "none" });
    expect(checkJson("")).toEqual({ kind: "none" });
    expect(checkJson("[".padEnd(5) + " ".repeat(4 * 1024 * 1024 + 10))).toEqual({ kind: "too-large" });
  });

  it("textExtension：按内容推断扩展名", () => {
    expect(textExtension('{"a":1}')).toBe("json");
    expect(textExtension("[1,2]")).toBe("json");
    expect(textExtension("<?xml version=\"1.0\"?><a/>")).toBe("xml");
    expect(textExtension("<!DOCTYPE html><html></html>")).toBe("html");
    expect(textExtension("# 标题\n\n正文")).toBe("md");
    expect(textExtension("```go\nx\n```")).toBe("md");
    expect(textExtension("id,name,score\n1,a,2\n2,b,3\n")).toBe("csv");
    expect(textExtension("a;b;c\n1;2;3\n")).toBe("csv");
    expect(textExtension("id,name\n1,a\n")).toBe("txt"); // 只有一个分隔符，不算 CSV
    expect(textExtension("just some text")).toBe("txt");
    expect(textExtension("   ")).toBe("txt");
  });
});
