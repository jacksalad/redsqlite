import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MAX_TOASTS, toastError, toastInfo, toastSuccess, toastWarn, useToastStore } from "./toastStore";

// 体验优化 9：错误提示不自动消失、不堆叠；提醒类仍然自动消失。
describe("toastStore", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    useToastStore.getState().dismissAll();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("错误不自动消失，提醒/成功/提示按各自的时长消失", () => {
    toastError(new Error("执行 SQL 失败: SQL logic error: no such column: nope (1)"));
    toastWarn("名称不能为空");
    toastSuccess("已保存");
    toastInfo("已复制");
    expect(useToastStore.getState().toasts.map((t) => t.kind)).toEqual(["error", "warn", "success", "info"]);

    vi.advanceTimersByTime(3000);
    expect(useToastStore.getState().toasts.map((t) => t.kind)).toEqual(["error", "warn"]);
    vi.advanceTimersByTime(2000);
    expect(useToastStore.getState().toasts.map((t) => t.kind)).toEqual(["error"]);
    vi.advanceTimersByTime(60_000);
    expect(useToastStore.getState().toasts.map((t) => t.kind)).toEqual(["error"]);
  });

  it("toastError 把 SQLite 报错翻成中文，原文保留在 detail 里", () => {
    toastError("插入数据失败: constraint failed: UNIQUE constraint failed: uq.code (2067)");
    const [toast] = useToastStore.getState().toasts;
    expect(toast.message).toBe("插入数据失败: 唯一约束冲突：「uq.code」的值已经存在");
    expect(toast.detail).toBe("constraint failed: UNIQUE constraint failed: uq.code (2067)");

    toastError("目标文件已存在");
    expect(useToastStore.getState().toasts[1]).toMatchObject({ message: "目标文件已存在", detail: undefined });
  });

  it("同一条提示还在屏幕上时不重复叠", () => {
    toastError("失败 A");
    toastError(new Error("失败 A"));
    toastWarn("名称不能为空");
    toastWarn("名称不能为空");
    expect(useToastStore.getState().toasts.map((t) => t.message)).toEqual(["失败 A", "名称不能为空"]);
  });

  it("超过上限时丢掉最早的", () => {
    for (let i = 1; i <= MAX_TOASTS + 2; i++) toastError(`失败 ${i}`);
    const toasts = useToastStore.getState().toasts;
    expect(toasts).toHaveLength(MAX_TOASTS);
    expect(toasts[0].message).toBe(`失败 3`);
    expect(toasts[MAX_TOASTS - 1].message).toBe(`失败 ${MAX_TOASTS + 2}`);
  });

  it("dismiss / dismissAll", () => {
    toastError("A");
    toastError("B");
    useToastStore.getState().dismiss(useToastStore.getState().toasts[0].id);
    expect(useToastStore.getState().toasts.map((t) => t.message)).toEqual(["B"]);
    useToastStore.getState().dismissAll();
    expect(useToastStore.getState().toasts).toEqual([]);
  });
});
