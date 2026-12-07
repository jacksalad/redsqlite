import { describe, expect, it } from "vitest";
import { pageSizeOptions, settleNumberInput } from "./settingsInput";

// 回归（P3-33）：设置弹窗逐键 clamp，输入 5000 的过程中先被抬到下限 100、再一路被改成 100000。
// 收拢只在失焦/保存时进行，范围内的值原样保留。
describe("settleNumberInput", () => {
  it("范围内的值原样保留", () => {
    expect(settleNumberInput("5000", 100, 1000000, 10000)).toBe(5000);
    expect(settleNumberInput(" 25 ", 10, 1000, 100)).toBe(25);
  });

  it("越界取边界值", () => {
    expect(settleNumberInput("5", 10, 1000, 100)).toBe(10);
    expect(settleNumberInput("5000000", 100, 1000000, 10000)).toBe(1000000);
  });

  it("空或非数字回落到原值；小数取整", () => {
    expect(settleNumberInput("", 10, 1000, 100)).toBe(100);
    expect(settleNumberInput("abc", 10, 1000, 100)).toBe(100);
    expect(settleNumberInput("12.6", 10, 1000, 100)).toBe(13);
  });
});

// 回归（P3-34）：每页行数下拉只有 50/100/200/500，设置里是其他值（如 25、1000）时下拉显示成 50。
describe("pageSizeOptions", () => {
  it("预设值升序", () => {
    expect(pageSizeOptions(100)).toEqual([50, 100, 200, 500]);
  });

  it("设置里的任意值并入选项", () => {
    expect(pageSizeOptions(25)).toEqual([25, 50, 100, 200, 500]);
    expect(pageSizeOptions(1000)).toEqual([50, 100, 200, 500, 1000]);
    expect(pageSizeOptions(150)).toEqual([50, 100, 150, 200, 500]);
  });

  it("非法值不并入", () => {
    expect(pageSizeOptions(0)).toEqual([50, 100, 200, 500]);
    expect(pageSizeOptions(Number.NaN)).toEqual([50, 100, 200, 500]);
  });
});
