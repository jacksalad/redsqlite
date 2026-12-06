import type { CellValue } from "../types";

/**
 * 列是否为 TEXT 亲和性。按 SQLite 的规则，类型名含 INT 的优先算整数，
 * 其次含 CHAR / CLOB / TEXT 的才是 TEXT。
 */
export function hasTextAffinity(columnType: string | undefined): boolean {
  const t = (columnType ?? "").toUpperCase();
  return !/INT/.test(t) && /CHAR|CLOB|TEXT/.test(t);
}

/**
 * 把用户在单元格里输入的文本转成要回传的值。
 * TEXT 亲和性的列原样回传——"01234" 若转成数字，SQLite 转回文本时前导零就没了、
 * "1.50" 会变成 "1.5"；其余列按字面样式识别整数/小数，超出 JS 安全整数范围的
 * 整数以字符串回传，由 SQLite 亲和性/后端还原（V3.0）。
 */
export function parseCellValue(
  text: string,
  columnType: string | undefined,
  setNull: boolean,
): CellValue {
  if (setNull) return null;
  if (hasTextAffinity(columnType)) return text;
  if (/^-?\d+$/.test(text)) {
    const n = Number.parseInt(text, 10);
    return Number.isSafeInteger(n) ? n : text;
  }
  if (/^-?\d+\.\d+([eE][+-]?\d+)?$/.test(text)) return Number.parseFloat(text);
  return text;
}

/**
 * 新增行表单的取值：TEXT 列保留首尾空白原样入库（空格也是数据）；
 * 其余列先去掉首尾空白再识别字面量（数字/日期里的首尾空格只会是误输）。
 */
export function cellInputValue(raw: string, columnType: string | undefined): CellValue {
  return parseCellValue(hasTextAffinity(columnType) ? raw : raw.trim(), columnType, false);
}
