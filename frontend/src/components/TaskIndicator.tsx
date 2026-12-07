import { useEffect, useState } from "react";
import { X } from "lucide-react";
import * as api from "../api";
import { toastError } from "../stores/toastStore";
import { useTasksStore } from "../stores/taskStore";
import {
  TASK_SHOW_DELAY_MS,
  elapsedText,
  kindLabel,
  progressText,
  taskPercent,
  visibleTasks,
} from "../utils/taskView";

/**
 * 长任务指示器（体验优化 2）：窗口右下角列出进行中的导出/导入/表重建/传输/行数统计/查询，
 * 显示进度与已运行时长，每一项都能中止。任务清单由后端经 task:update 事件推送
 * （见 utils/taskEvents.ts），这里只负责显示。
 */
export function TaskIndicator() {
  const tasks = useTasksStore((s) => s.tasks);
  // 有任务时每秒重绘一次，刷新"已运行时长"，并让刚满显示延迟的任务出现
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (tasks.length === 0) return;
    const refresh = () => setNow(Date.now());
    const id = window.setInterval(refresh, 1000);
    // 新任务登记后等它满显示延迟时再刷一次，避免这一秒内它该出现却没出现
    const nextUp = Math.min(...tasks.map((t) => t.startedAt)) + TASK_SHOW_DELAY_MS - Date.now();
    const timeout = window.setTimeout(refresh, Math.max(0, nextUp));
    return () => {
      window.clearInterval(id);
      window.clearTimeout(timeout);
    };
  }, [tasks]);

  const visible = visibleTasks(tasks, now);
  if (visible.length === 0) return null;

  const cancel = async (id: string) => {
    try {
      await api.cancelTask(id);
    } catch (err) {
      toastError(err);
    }
  };

  return (
    <div className="task-indicator" role="status" aria-live="polite">
      <div className="task-indicator-head">
        <span>后台任务 {visible.length}</span>
        {visible.filter((t) => !t.cancelling).length > 1 && (
          <button
            className="link-btn"
            onClick={() => visible.forEach((t) => void cancel(t.id))}
            title="中止全部后台任务"
          >
            全部中止
          </button>
        )}
      </div>
      {visible.map((t) => {
        const pct = taskPercent(t);
        return (
          <div key={t.id} className="task-row">
            <span className="task-kind">{kindLabel(t.kind)}</span>
            <div className="task-body">
              <div className="task-label" title={t.label}>
                {t.label}
              </div>
              <div className="task-progress">
                {pct !== null && (
                  <div className="task-bar">
                    <div className="task-bar-fill" style={{ width: `${pct}%` }} />
                  </div>
                )}
                <span className="task-detail">
                  {progressText(t)} · {elapsedText(t.startedAt, now)}
                </span>
              </div>
            </div>
            <button
              className="icon-btn"
              onClick={() => void cancel(t.id)}
              disabled={t.cancelling}
              title={t.cancelling ? "正在取消…" : "中止"}
              aria-label={`中止 ${t.label}`}
            >
              <X size={12} />
            </button>
          </div>
        );
      })}
    </div>
  );
}
