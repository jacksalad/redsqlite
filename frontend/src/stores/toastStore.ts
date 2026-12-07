import { create } from "zustand";
import { describeError } from "../utils/sqlError";

/** warn：输入/操作前提不满足的提醒（自动消失）；error：操作失败（不自动消失）。 */
export type ToastKind = "error" | "warn" | "success" | "info";

export interface ToastItem {
  id: number;
  kind: ToastKind;
  /** 说明文本；错误类是中文化之后的（见 utils/sqlError） */
  message: string;
  /** 错误的原始消息（识别出的 SQLite 错误才有），显示在说明下方，复制时一并带上 */
  detail?: string;
}

interface ToastState {
  toasts: ToastItem[];
  push: (kind: ToastKind, message: string, detail?: string) => void;
  dismiss: (id: number) => void;
  dismissAll: () => void;
}

/** 同屏最多保留的条数：超出的从最早的开始丢（错误不自动消失，得防堆积）。 */
export const MAX_TOASTS = 5;

/** 自动消失的时长。错误不自动消失（体验优化 9）：带约束名、文件路径的报错 6 秒读不完，
 *  读不到就只能靠复现；提醒类（"名称不能为空"）仍自动消失。 */
const TTL_MS: Record<Exclude<ToastKind, "error">, number> = {
  warn: 5000,
  success: 3000,
  info: 3000,
};

let nextId = 1;

export const useToastStore = create<ToastState>((set, get) => ({
  toasts: [],
  push: (kind, message, detail) => {
    // 同一条提示还在屏幕上就不再叠一条（连续点同一个按钮、重复触发同一个失败）
    if (get().toasts.some((t) => t.kind === kind && t.message === message && t.detail === detail)) {
      return;
    }
    const id = nextId++;
    set((s) => {
      const next = [...s.toasts, { id, kind, message, detail }];
      return { toasts: next.length > MAX_TOASTS ? next.slice(next.length - MAX_TOASTS) : next };
    });
    if (kind === "error") return;
    setTimeout(() => {
      set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) }));
    }, TTL_MS[kind]);
  },
  dismiss: (id) => set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),
  dismissAll: () => set({ toasts: [] }),
}));

/** 便捷方法：在组件外报告错误。SQLite 的英文报错翻成中文说明，原文保留在 detail 里。 */
export function toastError(error: unknown): void {
  const { summary, detail } = describeError(error);
  useToastStore.getState().push("error", summary, detail ?? undefined);
}

/** 操作前提不满足的提醒（不是失败）：名称没填、还没选目标这类。 */
export function toastWarn(message: string): void {
  useToastStore.getState().push("warn", message);
}

export function toastSuccess(message: string): void {
  useToastStore.getState().push("success", message);
}

export function toastInfo(message: string): void {
  useToastStore.getState().push("info", message);
}
