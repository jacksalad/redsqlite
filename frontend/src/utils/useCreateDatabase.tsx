import { useRef, useState } from "react";
import * as api from "../api";
import { getErrorMessage } from "../api/errors";
import { ConfirmDialog } from "../components/Modal";
import { useConnectionsStore } from "../stores/connectionsStore";
import { toastError, toastSuccess } from "../stores/toastStore";
import { baseName } from "./openFiles";

/** 目标文件已存在、等待用户确认是否覆盖。 */
interface OverwritePrompt {
  path: string;
}

/**
 * "新建数据库"流程（体验优化 6）：选保存位置 → 建一个空文件 → 打开。
 * 目标文件已存在时后端先拒绝，这里让用户确认是否覆盖——覆盖会连同桌边的
 * -wal / -shm / -journal 一起删掉，是不可恢复的操作。dialog 由调用方渲染。
 */
export function useCreateDatabase() {
  const [prompt, setPrompt] = useState<OverwritePrompt | null>(null);
  const [busy, setBusy] = useState(false);
  // 从弹出保存对话框到打开为止全程互斥：重复点击、对话框按钮连点都不会再起一轮
  const inFlight = useRef(false);

  const run = async (path: string, overwrite: boolean) => {
    try {
      const actual = await api.createDatabaseFile(path, overwrite);
      await useConnectionsStore.getState().open(actual);
      toastSuccess(`已新建数据库 ${baseName(actual)}`);
      setPrompt(null);
    } catch (error) {
      // 目标文件已存在：交给用户决定是否覆盖
      if (!overwrite && getErrorMessage(error).includes("已存在")) {
        setPrompt({ path });
      } else {
        toastError(error);
        setPrompt(null);
      }
    }
  };

  /** 弹出保存对话框开始新建；用户取消时什么都不发生。 */
  const start = async () => {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    try {
      const path = await api.pickNewDatabasePath();
      if (path) await run(path, false);
    } catch (error) {
      toastError(error);
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  };

  /** 覆盖确认框里点了"覆盖"。 */
  const confirmOverwrite = async () => {
    if (!prompt || inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    try {
      await run(prompt.path, true);
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  };

  const dialog = prompt ? (
    <ConfirmDialog
      title="覆盖已有文件？"
      message={`「${baseName(prompt.path)}」已经存在。覆盖会用一个空数据库替换它，连同它旁边的 -wal / -shm / -journal 日志文件一起清空，无法恢复。`}
      confirmText="覆盖"
      onConfirm={() => void confirmOverwrite()}
      onCancel={() => setPrompt(null)}
    />
  ) : null;

  return { start, busy, dialog };
}
