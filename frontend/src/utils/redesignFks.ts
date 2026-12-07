import type { ForeignKeyInfo } from "../types";

/** 表上的一条现有外键（体验优化 8）。复合外键在 PRAGMA foreign_key_list 里每个列一行、共用一个 id，这里聚合成一条。 */
export interface ExistingFk {
  id: number;
  /** 本表列（复合外键多列，按 seq 排序）。 */
  columns: string[];
  refTable: string;
  /** 被引用列；空 = 引用父表主键。 */
  refColumns: string[];
  onDelete: string;
  onUpdate: string;
  drop: boolean;
}

/** 把 foreign_key_list 的行按 id 聚合成外键清单（顺序以第一次出现的 id 为准）。 */
export function groupForeignKeys(list: ForeignKeyInfo[]): ExistingFk[] {
  const out: ExistingFk[] = [];
  for (const row of list) {
    let fk = out.find((f) => f.id === row.id);
    if (!fk) {
      fk = {
        id: row.id,
        columns: [],
        refTable: row.refTable,
        refColumns: [],
        onDelete: row.onDelete ?? "",
        onUpdate: row.onUpdate ?? "",
        drop: false,
      };
      out.push(fk);
    }
    fk.columns.push(row.column);
    fk.refColumns.push(row.refColumn ?? "");
  }
  return out;
}

/** 外键的一行可读描述：`(a, b) REFERENCES t(x, y) ON DELETE CASCADE`。 */
export function describeFk(fk: ExistingFk): string {
  const explicit = fk.refColumns.every((c) => c !== "");
  let text = `(${fk.columns.join(", ")}) REFERENCES ${fk.refTable}`;
  text += explicit ? `(${fk.refColumns.join(", ")})` : "（主键）";
  for (const [label, action] of [
    ["ON DELETE", fk.onDelete],
    ["ON UPDATE", fk.onUpdate],
  ] as const) {
    if (action && action.toUpperCase() !== "NO ACTION") text += ` ${label} ${action}`;
  }
  return text;
}
