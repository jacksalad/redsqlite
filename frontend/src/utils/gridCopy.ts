import { isBigintMarker, isBlobMarker, isTruncatedMarker, type CellValue } from "../types";
import { formatBytes } from "./format";

/**
 * 单元格的复制文本（体验优化 4）：NULL → 空串（贴到表格里就是空格子）；
 * BLOB → 占位符（Base64 对人没用）；截断文本只有拿到的部分；大整数按十进制字符串。
 */
export function cellCopyText(cell: CellValue | undefined): string {
  if (cell === null || cell === undefined) return "";
  if (isBlobMarker(cell)) return `[BLOB ${formatBytes(cell.size)}]`;
  if (isBigintMarker(cell)) return cell.str;
  if (isTruncatedMarker(cell)) return cell.value;
  return String(cell);
}

/** TSV 字段：含制表符/换行/引号的值按 CSV 规则加引号（Excel / Sheets 粘贴时能还原）。 */
export function tsvField(v: string): string {
  return /[\t\r\n"]/.test(v) ? `"${v.replace(/"/g, '""')}"` : v;
}

/** 多行复制成带表头的 TSV。 */
export function rowsToTsv(
  columns: readonly string[],
  rows: readonly (readonly CellValue[])[] | null | undefined,
): string {
  const lines = [columns.map(tsvField).join("\t")];
  for (const row of rows ?? []) {
    lines.push(columns.map((_, i) => tsvField(cellCopyText(row?.[i]))).join("\t"));
  }
  return lines.join("\n");
}
