import type { TaskInfo } from "../types";

/** 任务持续超过这个时间才显示：几十毫秒就结束的导出/查询不值得在角落里闪一下。 */
export const TASK_SHOW_DELAY_MS = 400;

/** 任务类型的显示名。 */
export function kindLabel(kind: string): string {
  switch (kind) {
    case "export":
      return "导出";
    case "import":
      return "导入";
    case "redesign":
      return "表重建";
    case "transfer":
      return "传输";
    case "count":
      return "行数统计";
    case "query":
      return "查询";
    default:
      return kind;
  }
}

/** 界面上要显示的任务：刚开始（还没到显示延迟）的不显示，正在收尾的取消始终显示。 */
export function visibleTasks(tasks: TaskInfo[], now: number): TaskInfo[] {
  return tasks.filter((t) => t.cancelling || now - t.startedAt >= TASK_SHOW_DELAY_MS);
}

/** 进度百分比（0–100）；总量未知或还没开始时为 null。 */
export function taskPercent(task: TaskInfo): number | null {
  if (task.total <= 0 || task.current <= 0) return null;
  return Math.min(100, Math.floor((task.current / task.total) * 100));
}

function phaseText(phase: string): string {
  switch (phase) {
    case "export":
      return "写出中";
    case "import":
      return "写入中";
    case "copy":
      return "拷贝数据";
    case "finalize":
      return "重建索引 / 触发器";
    default:
      return "执行中";
  }
}

/** 进度文案：总量已知给"已处理 / 总量 · 百分比"，未知给已处理量，都还没有就显示阶段。 */
export function progressText(task: TaskInfo): string {
  if (task.cancelling) return "正在取消…";
  if (task.total > 0 && task.current > 0) {
    const pct = taskPercent(task) ?? 0;
    return `${task.current.toLocaleString()} / ${task.total.toLocaleString()} · ${pct}%`;
  }
  if (task.current > 0) return `已处理 ${task.current.toLocaleString()} 行`;
  return phaseText(task.phase);
}

/** 已运行时长文案（如"3 秒"、"1 分 05 秒"）。 */
export function elapsedText(startedAt: number, now: number): string {
  const seconds = Math.max(0, Math.floor((now - startedAt) / 1000));
  if (seconds < 60) return `${seconds} 秒`;
  const m = Math.floor(seconds / 60);
  const s = seconds % 60;
  return `${m} 分 ${String(s).padStart(2, "0")} 秒`;
}
