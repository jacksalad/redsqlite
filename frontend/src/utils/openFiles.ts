import { Events } from "@wailsio/runtime";
import * as api from "../api";
import { toastError, toastInfo } from "../stores/toastStore";
import { useConnectionsStore } from "../stores/connectionsStore";
import { NOTICE_EVENT, OPEN_FILES_EVENT } from "./constants";

/**
 * 外部触发的"打开数据库"（体验优化 6）：命令行参数 / 文件关联（第二个实例把参数转交过来）、
 * 把 .db 文件拖进窗口。三条路都由 Go 侧登记进同一个队列，前端在这里取走并打开。
 */

/** 路径里的文件名（分隔符 / 与 \ 都认）。 */
export function baseName(path: string): string {
  const cut = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"));
  const name = cut < 0 ? path : path.slice(cut + 1);
  return name || path;
}

/** 该路径当前是否已打开（Go 侧给的路径都是绝对路径，直接比较）。 */
export function isOpenPath(path: string): boolean {
  return useConnectionsStore.getState().conns.some((c) => c.info.path === path);
}

/**
 * 逐个打开一批数据库文件：某个失败（连接 store 自己会报错）不耽误其余的。
 * 新打开的给一条提示——文件关联和拖放时用户看不到是哪一步触发了打开。
 */
export async function openFiles(paths: string[]): Promise<void> {
  for (const path of paths) {
    const alreadyOpen = isOpenPath(path);
    if ((await useConnectionsStore.getState().open(path)) && !alreadyOpen) {
      toastInfo(`已打开 ${baseName(path)}`);
    }
  }
}

let draining: Promise<void> = Promise.resolve();

/**
 * 取走并打开后端登记的全部待打开文件。多次触发排队执行：
 * 取走即清空，所以每批互不重叠，也不会并发改连接 store。
 */
export function drainOpenFiles(): Promise<void> {
  draining = draining.then(async () => {
    try {
      await openFiles(await api.takeOpenFiles());
    } catch (error) {
      toastError(error);
    }
  });
  return draining;
}

let watching = false;

/**
 * 订阅"有文件待打开"事件，并取走启动时登记的文件（整个应用只做一次）。
 * restore 是启动时要先做的一步（恢复上次的工作现场，体验优化 10）：排在第一批文件之前，
 * 启动参数里的文件加在恢复出来的连接之后。返回的 promise 在恢复与第一批文件处理完后结束。
 */
export function watchOpenFiles(restore?: () => Promise<void>): Promise<void> {
  if (watching) return Promise.resolve();
  watching = true;
  // 先订阅再取：订阅之前登记的文件（启动参数）由这一次取走，之后到达的走事件
  Events.On(OPEN_FILES_EVENT, () => {
    void drainOpenFiles();
  });
  // 拖放不是前端发起的，后端的提示（比如拖进来的不是数据库文件）经事件弹出来
  Events.On(NOTICE_EVENT, (ev) => {
    const text = typeof ev.data === "string" ? ev.data.trim() : "";
    if (text) toastInfo(text);
  });
  draining = draining.then(async () => {
    if (!restore) return;
    try {
      await restore();
    } catch (error) {
      toastError(error);
    }
  });
  void drainOpenFiles();
  return draining;
}
