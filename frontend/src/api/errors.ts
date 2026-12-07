/** 长任务被用户中止。后端给导出/导入/表重建/传输的取消提示里都带"已取消"，
 *  查询的是"已中止"——中止不是失败，界面按提示处理而不是当错误弹出。 */
export function isCancelledError(error: unknown): boolean {
  const message = getErrorMessage(error);
  return message.includes("已取消") || message.includes("已中止");
}

/** 统一的错误消息提取（文档 12）。 */
export function getErrorMessage(error: unknown): string {
  if (error === null || error === undefined) {
    return "未知错误";
  }
  if (error instanceof Error) {
    return error.message;
  }
  if (typeof error === "string") {
    return error;
  }
  if (typeof error === "object") {
    const anyErr = error as { message?: unknown; data?: unknown };
    if (typeof anyErr.message === "string") {
      return anyErr.message;
    }
    if (typeof anyErr.data === "string") {
      return anyErr.data;
    }
  }
  return String(error);
}
