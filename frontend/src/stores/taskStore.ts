import { create } from "zustand";
import type { TaskInfo } from "../types";

interface TasksState {
  /** 当前后端登记的全部长任务：每次变化后端推送整份快照，直接整体替换。 */
  tasks: TaskInfo[];
  setTasks: (tasks: TaskInfo[]) => void;
}

export const useTasksStore = create<TasksState>((set) => ({
  tasks: [],
  setTasks: (tasks) => set({ tasks }),
}));
