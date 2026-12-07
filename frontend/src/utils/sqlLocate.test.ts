import { describe, expect, it } from "vitest";
import { errorToken, locateError, locateSqlToken } from "./sqlLocate";

// 体验优化 1：报错时把出错的词映射回编辑器（SQLite 不给偏移，只能按消息里的词回找）。
describe("errorToken", () => {
  it("从常见 SQLite 错误消息里取出可定位的词", () => {
    expect(errorToken('near "FORM": syntax error')).toBe("FORM");
    expect(errorToken("no such column: name")).toBe("name");
    expect(errorToken("no such column: u.nam")).toBe("u.nam");
    expect(errorToken('no such table: "Users"')).toBe("Users");
    expect(errorToken("ambiguous column name: id")).toBe("id");
    expect(errorToken("table t has no column named foo")).toBe("foo");
    expect(errorToken('unrecognized token: "SELCT"')).toBe("SELCT");
  });

  it("没有可定位的词时返回 null", () => {
    expect(errorToken("incomplete input")).toBeNull();
    expect(errorToken("database is locked")).toBeNull();
    expect(errorToken('near "": syntax error')).toBeNull();
  });

  // 回归：GUI 冒烟时高亮从未出现——驱动返回的消息带分类前缀与错误码后缀，服务层还会再包一层
  it("真实消息带前缀与错误码后缀时也能取到词", () => {
    expect(errorToken("执行 SQL 失败: SQL logic error: no such column: nope (1)")).toBe("nope");
    expect(errorToken('SQL logic error: near "FORM": syntax error (1)')).toBe("FORM");
    expect(errorToken("no such table: main.Users (1)")).toBe("main.Users");
    expect(locateError("SELECT nope FROM users", "SQL logic error: no such column: nope (1)")).toEqual({
      start: 7,
      end: 11,
    });
  });
});

describe("locateSqlToken", () => {
  it("定位到不在字符串与注释里的词，且按整词匹配", () => {
    expect(locateSqlToken("SELECT name FROM users -- name\n", "name")).toEqual({ start: 7, end: 11 });
    expect(locateSqlToken("SELECT 'from' FORM t", "FORM")).toEqual({ start: 14, end: 18 });
    expect(locateSqlToken("SELECT id, idx FROM t", "id")).toEqual({ start: 7, end: 9 });
  });

  it("跳过注释与字符串里的同名词", () => {
    expect(locateSqlToken("/* FORM */ SELECT 1 FORM t", "FORM")).toEqual({ start: 20, end: 24 });
    expect(locateSqlToken("SELECT 'FORM' FORM t", "FORM")).toEqual({ start: 14, end: 18 });
  });

  it("引号标识符里的列名定位到引号里面", () => {
    expect(locateSqlToken('SELECT "x" FROM t', "x")).toEqual({ start: 8, end: 9 });
    // 标识符与裸词都出现时取先出现的那个
    expect(locateSqlToken('SELECT "FORM" FORM t', "FORM")).toEqual({ start: 8, end: 12 });
  });

  it("带表限定名的词找不到时退回列名本身", () => {
    expect(locateSqlToken("SELECT u.nam FROM users u", "u.nam")).toEqual({ start: 7, end: 12 });
    expect(locateSqlToken("SELECT nam FROM users u", "u.nam")).toEqual({ start: 7, end: 10 });
  });

  it("找不到返回 null", () => {
    expect(locateSqlToken("SELECT 1", "name")).toBeNull();
  });
});

describe("locateError", () => {
  it("出错词在语句里的位置", () => {
    expect(locateError("SELECT FORM t", 'near "FORM": syntax error')).toEqual({ start: 7, end: 11 });
  });

  it("消息里没有可定位的词时返回 null", () => {
    expect(locateError("SELECT", "incomplete input")).toBeNull();
  });
});
