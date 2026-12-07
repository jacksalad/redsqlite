import type { ColumnInfo } from "../types";

/**
 * 导入时必须映射的字段：NOT NULL 且没有默认值。导入引擎只写映射列，其余列由 INSERT
 * 取默认值，所以带默认值的 NOT NULL 字段留空是合法的；主键（INTEGER PRIMARY KEY 自增）不强制。
 */
export function requiresImportMapping(
  col: Pick<ColumnInfo, "notNull" | "primaryKey" | "defaultValue">,
): boolean {
  if (!col.notNull || col.primaryKey) return false;
  const d = col.defaultValue;
  if (d == null) return true;
  // table_info 里的默认值是建表语句原文：NULL 等于没有默认值
  const text = String(d).trim();
  return text === "" || text.toUpperCase() === "NULL";
}
