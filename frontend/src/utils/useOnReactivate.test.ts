import { describe, expect, it } from "vitest";
import { isReactivation } from "./useOnReactivate";

// 冒烟测试抓到过一次判定写反：切回 Tab 后页面不刷新。这里钉死"重新激活"的语义。
describe("isReactivation", () => {
  it("刚挂载（尚无历史）不算重新激活：挂载时页面自己会加载", () => {
    expect(isReactivation(null, true)).toBe(false);
    expect(isReactivation(null, false)).toBe(false);
  });

  it("非激活 → 激活 算重新激活", () => {
    expect(isReactivation(false, true)).toBe(true);
  });

  it("保持激活、切走、保持非激活 都不算", () => {
    expect(isReactivation(true, true)).toBe(false);
    expect(isReactivation(true, false)).toBe(false);
    expect(isReactivation(false, false)).toBe(false);
  });
});
