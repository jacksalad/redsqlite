/**
 * 设置弹窗里数字输入的收拢：在失焦/保存时调用，而不是逐键 clamp——
 * 逐键 clamp 会把正在输入的 5000 先抬到下限 100、再一路改成 100000。
 * 范围内原样采用；越界取边界值；空或非数字回落到 fallback；小数取整（设置项都是整数）。
 */
export function settleNumberInput(text: string, min: number, max: number, fallback: number): number {
  const t = text.trim();
  const n = Number(t);
  if (t === "" || !Number.isFinite(n)) return fallback;
  return Math.min(max, Math.max(min, Math.round(n)));
}

/** 每页行数下拉的选项：预设值加上当前值（设置里可以是 10–1000 的任意值）。 */
export function pageSizeOptions(current: number, presets: number[] = [50, 100, 200, 500]): number[] {
  const set = new Set(presets);
  if (Number.isInteger(current) && current > 0) set.add(current);
  return [...set].sort((a, b) => a - b);
}
