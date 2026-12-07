import { describe, expect, it } from "vitest";
import { requiresImportMapping } from "./importMapping";

// 回归（P3-35）：导入向导把所有未映射的 NOT NULL 字段都当成阻断项，包括带默认值的——
// 导入引擎只写映射列，其余列由 INSERT 取默认值，这类字段留空完全合法。
describe("requiresImportMapping", () => {
  it("NOT NULL 且没有默认值必须映射", () => {
    expect(requiresImportMapping({ notNull: true, primaryKey: false, defaultValue: null })).toBe(true);
    expect(requiresImportMapping({ notNull: true, primaryKey: false, defaultValue: undefined })).toBe(true);
    expect(requiresImportMapping({ notNull: true, primaryKey: false, defaultValue: "NULL" })).toBe(true);
    expect(requiresImportMapping({ notNull: true, primaryKey: false, defaultValue: " null " })).toBe(true);
    expect(requiresImportMapping({ notNull: true, primaryKey: false, defaultValue: "" })).toBe(true);
  });

  it("有默认值的 NOT NULL 字段可以不映射", () => {
    expect(requiresImportMapping({ notNull: true, primaryKey: false, defaultValue: "'x'" })).toBe(false);
    expect(requiresImportMapping({ notNull: true, primaryKey: false, defaultValue: "0" })).toBe(false);
    expect(requiresImportMapping({ notNull: true, primaryKey: false, defaultValue: 0 })).toBe(false);
  });

  it("可空字段与主键不强制", () => {
    expect(requiresImportMapping({ notNull: false, primaryKey: false, defaultValue: null })).toBe(false);
    expect(requiresImportMapping({ notNull: false, primaryKey: true, defaultValue: null })).toBe(false);
  });
});
