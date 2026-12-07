import { Events } from "@wailsio/runtime";
import * as api from "../api";
import { useTasksStore } from "../stores/taskStore";
import { TASK_UPDATE_EVENT } from "./constants";
import type { TaskInfo } from "../types";

let watching = false;

/** 订阅长任务清单（整个应用只订阅一次），并同步一次当前清单以防错过事件。 */
export function watchTasks(): void {
  if (watching) return;
  watching = true;
  Events.On(TASK_UPDATE_EVENT, (ev) => {
    const data = ev.data as TaskInfo[] | null | undefined;
    useTasksStore.getState().setTasks(Array.isArray(data) ? data : []);
  });
  api
    .listTasks()
    .then((list) => useTasksStore.getState().setTasks(list))
    .catch(() => {
      // 拿不到初始清单不影响使用，后续事件会补上
    });
}
