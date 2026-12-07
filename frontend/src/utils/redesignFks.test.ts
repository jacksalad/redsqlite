import { describe, expect, it } from "vitest";
import type { ForeignKeyInfo } from "../types";
import { describeFk, groupForeignKeys } from "./redesignFks";

const row = (id: number, seq: number, column: string, refTable: string, refColumn: string): ForeignKeyInfo => ({
  id,
  seq,
  column,
  refTable,
  refColumn,
  onDelete: "NO ACTION",
  onUpdate: "",
}) as ForeignKeyInfo;

describe("groupForeignKeys", () => {
  it("复合外键的各行按 id 聚合成一条", () => {
    const list = [
      row(0, 0, "a", "pair", "k1"),
      row(0, 1, "b", "pair", "k2"),
      row(1, 0, "pa", "parent", "id"),
    ];
    const fks = groupForeignKeys(list);
    expect(fks.map((f) => f.id)).toEqual([0, 1]);
    expect(fks[0].columns).toEqual(["a", "b"]);
    expect(fks[0].refColumns).toEqual(["k1", "k2"]);
    expect(fks[1].columns).toEqual(["pa"]);
    expect(fks.every((f) => f.drop === false)).toBe(true);
  });

  it("引用列缺失（引用父表主键）时保留空串占位", () => {
    const fks = groupForeignKeys([row(0, 0, "pa", "parent", "")]);
    expect(fks[0].refColumns).toEqual([""]);
    expect(describeFk(fks[0])).toBe("(pa) REFERENCES parent（主键）");
  });

  it("空列表与 undefined（bindings 可空）都得到空数组", () => {
    expect(groupForeignKeys([])).toEqual([]);
  });
});

describe("describeFk", () => {
  it("带动作子句的外键", () => {
    const fk = { ...groupForeignKeys([row(0, 0, "uid", "users", "id")])[0], onDelete: "CASCADE", onUpdate: "CASCADE" };
    expect(describeFk(fk)).toBe("(uid) REFERENCES users(id) ON DELETE CASCADE ON UPDATE CASCADE");
  });
});
