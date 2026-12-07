import { AlertCircle, CheckCircle2, Copy, Info, TriangleAlert, X } from "lucide-react";
import { useToastStore, type ToastItem, type ToastKind } from "../stores/toastStore";
import { copyText } from "../utils/clipboard";

const ICONS: Record<ToastKind, typeof Info> = {
  error: AlertCircle,
  warn: TriangleAlert,
  success: CheckCircle2,
  info: Info,
};

/** 复制完整的错误信息（中文说明 + 原始消息），结果用提示反馈。 */
export async function copyReport(item: Pick<ToastItem, "message" | "detail">): Promise<void> {
  try {
    await copyText(item.detail ? `${item.message}\n${item.detail}` : item.message);
    useToastStore.getState().push("info", "已复制错误信息");
  } catch (err) {
    useToastStore.getState().push("error", `复制失败：${err instanceof Error ? err.message : String(err)}`);
  }
}

/** 全局错误/提示浮层。错误不自动消失、可复制（体验优化 9）；提醒/成功/提示自动消失。 */
export function ToastHost() {
  const toasts = useToastStore((s) => s.toasts);
  const dismiss = useToastStore((s) => s.dismiss);
  const dismissAll = useToastStore((s) => s.dismissAll);

  if (toasts.length === 0) return null;

  return (
    <div className="toast-host" role="status" aria-live="polite">
      {toasts.length >= 3 && (
        <button className="toast-clear" onClick={dismissAll}>
          全部关闭（{toasts.length}）
        </button>
      )}
      {toasts.map((t) => {
        const Icon = ICONS[t.kind];
        return (
          <div key={t.id} className={`toast toast-${t.kind}`}>
            <Icon size={15} className="toast-icon" />
            <div className="toast-body">
              <span className="toast-message">{t.message}</span>
              {t.detail && <span className="toast-detail">{t.detail}</span>}
            </div>
            {t.kind === "error" && (
              <button
                className="icon-btn"
                title="复制错误信息"
                aria-label="复制错误信息"
                onClick={() => void copyReport(t)}
              >
                <Copy size={13} />
              </button>
            )}
            <button className="icon-btn" onClick={() => dismiss(t.id)} aria-label="关闭提示">
              <X size={13} />
            </button>
          </div>
        );
      })}
    </div>
  );
}
