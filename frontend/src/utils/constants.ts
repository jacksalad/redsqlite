/** 无主键表行定位列名（与后端 identifier.RowidName 对应）。 */
export const ROWID_COLUMN = "__rowid__";

/** 表重建进度事件名（与后端 services.RedesignProgressEvent 对应，V3.0）。 */
export const REDESIGN_PROGRESS_EVENT = "redesign:progress";

/** 跨连接传输进度事件名（与后端 services.TransferProgressEvent 对应，V3.0）。 */
export const TRANSFER_PROGRESS_EVENT = "transfer:progress";

/** 长任务清单变化事件名（与后端 taskreg.EventName 对应）；data 是当前全部任务的快照。 */
export const TASK_UPDATE_EVENT = "task:update";

/** "有数据库文件等着打开"事件名（与后端 services.EventOpenFiles 对应）；收到后调 takeOpenFiles 取走。 */
export const OPEN_FILES_EVENT = "database:openFiles";

/** 后端的一句提示（与后端 services.EventNotice 对应）；data 是消息文本。 */
export const NOTICE_EVENT = "app:notice";
