import { describe, expect, it } from "vitest";
import type { TaskInfo } from "../types";
import {
  elapsedText,
  kindLabel,
  progressText,
  taskPercent,
  visibleTasks,
} from "./taskView";

// 体验优化 2：全局任务指示器只显示持续了一段时间的任务，文案按已知/未知总量区分。
const task = (patch: Partial<TaskInfo>): TaskInfo => ({
  id: "t1",
  kind: "export",
  connId: "c1",
  label: "导出表 users",
  phase: "export",
  current: 0,
  total: 0,
  startedAt: 1000,
  cancelling: false,
  ...patch,
});

describe("visibleTasks", () => {
  it("刚开始的任务不显示，超过显示延迟的才显示", () => {
    const tasks = [task({ id: "a", startedAt: 5000 }), task({ id: "b", startedAt: 5550 })];
    // now = 5900：a 已运行 900ms，b 才 350ms
    expect(visibleTasks(tasks, 5900).map((t) => t.id)).toEqual(["a"]);
    expect(visibleTasks(tasks, 5950).map((t) => t.id)).toEqual(["a", "b"]);
  });

  it("正在取消的任务不论多久都显示", () => {
    expect(visibleTasks([task({ cancelling: true })], 1001)).toHaveLength(1);
  });
});

describe("progressText / taskPercent", () => {
  it("总量已知：已处理 / 总量与百分比", () => {
    const t = task({ current: 2500, total: 10000 });
    expect(progressText(t)).toBe("2,500 / 10,000 · 25%");
    expect(taskPercent(t)).toBe(25);
  });

  it("总量未知：只给已处理量，没有百分比", () => {
    const t = task({ current: 300 });
    expect(progressText(t)).toBe("已处理 300 行");
    expect(taskPercent(t)).toBeNull();
  });

  it("还没开始处理：显示阶段", () => {
    expect(progressText(task({}))).toBe("写出中");
    expect(progressText(task({ phase: "copy" }))).toBe("拷贝数据");
    expect(taskPercent(task({}))).toBeNull();
  });

  it("超过总量时百分比封顶 100", () => {
    expect(taskPercent(task({ current: 12, total: 10 }))).toBe(100);
  });

  it("正在取消时显示取消中", () => {
    expect(progressText(task({ cancelling: true, current: 5, total: 10 }))).toBe("正在取消…");
  });
});

describe("kindLabel / elapsedText", () => {
  it("任务类型的显示名", () => {
    expect(kindLabel("export")).toBe("导出");
    expect(kindLabel("redesign")).toBe("表重建");
    expect(kindLabel("unknown")).toBe("unknown");
  });

  it("已运行时长", () => {
    expect(elapsedText(1000, 1000)).toBe("0 秒");
    expect(elapsedText(1000, 12500)).toBe("11 秒");
    expect(elapsedText(1000, 1000 + 65_400)).toBe("1 分 05 秒");
  });
});
