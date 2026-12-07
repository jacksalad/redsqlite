import type { SqlSpan } from "../types";

/**
 * 光标所在的语句。后端给出的区间：Start 是语句的第一个有效字符（前面的空白与注释归它自己），
 * End 在结束分号之后。规则：
 *   - 光标在最后一条的 End 之后（或整个编辑器末尾）→ 最后一条；
 *   - 光标在某条语句的 Start 之后 → 这条（含它前面的空白与注释）；
 *   - 光标落在两条语句之间（上一条的分号之后、下一条的前导空白之前）：只有隔着换行才算
 *     下一条的——停在同一行的分号后面（点在一行末尾）人还是在看这一行，归上一条。
 * text 是编辑器全文，用来判断光标与上一条之间有没有换行。
 */
export function statementAt(spans: SqlSpan[], cursor: number, text: string): SqlSpan | null {
  const idx = spans.findIndex((s) => cursor < s.end);
  if (idx < 0) return spans.length > 0 ? spans[spans.length - 1] : null;
  if (idx === 0 || cursor >= spans[idx].start) return spans[idx];
  const prev = spans[idx - 1];
  return /[\r\n]/.test(text.slice(prev.end, cursor)) ? spans[idx] : prev;
}
