import { Copy } from "lucide-react";
import { explainError } from "../utils/sqlError";
import { copyReport } from "./ToastHost";

/** 页面内的错误横幅：SQLite 的英文报错翻成中文说明，原始消息跟在下面，可一键复制
 *  （体验优化 9）。传入的仍是原始消息文本。 */
export function ErrorBanner({ message }: { message: string }) {
  const { summary, detail } = explainError(message);
  return (
    <div className="error-banner" role="alert">
      <div className="error-banner-text">
        <span>{summary}</span>
        {detail && <span className="error-banner-detail">{detail}</span>}
      </div>
      <button
        className="icon-btn"
        title="复制错误信息"
        aria-label="复制错误信息"
        onClick={() => void copyReport({ message: summary, detail: detail ?? undefined })}
      >
        <Copy size={13} />
      </button>
    </div>
  );
}
