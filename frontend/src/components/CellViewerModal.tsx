import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Copy, FileDown, FolderOpen, Pencil } from "lucide-react";
import * as api from "../api";
import { getErrorMessage } from "../api/errors";
import { Modal } from "./Modal";
import { ErrorBanner } from "./ErrorBanner";
import { toastError, toastSuccess } from "../stores/toastStore";
import { detectImageKind } from "../utils/blobkind";
import { parseCellValue } from "../utils/cellInput";
import {
  JSON_PRETTY_LIMIT,
  bytesToText,
  checkJson,
  decodeBase64,
  hexDump,
  looksLikeText,
  textExtension,
} from "../utils/cellView";
import { copyText } from "../utils/clipboard";
import { formatBytes } from "../utils/format";

export type CellViewerKind = "blob" | "text";

interface CellViewerModalProps {
  connId: string;
  table: string;
  /** 行定位（主键 / rowid 映射）。 */
  keyMap: Record<string, unknown>;
  column: string;
  /** 列的声明类型：编辑全文时决定输入是否按数字回传。 */
  columnType?: string;
  /** blob：按二进制读取（BLOB 标记）；text：按文本读取（长文本、多行编辑全文）。 */
  kind: CellViewerKind;
  /** 该列是否可写（视图 / 主键列 / 只读库 / 影子表为 false）。 */
  editable: boolean;
  onClose: () => void;
  /** 写入成功后回调（刷新数据）。 */
  onSaved: () => void;
}

type ViewKey = "image" | "text" | "json" | "hex" | "base64";

/** 文本视图首次渲染的字符数：更长的分批显示，每次翻倍（一次画几十 MB 会卡住界面）。 */
const TEXT_STEP = 256 * 1024;
/** 十六进制视图分批显示的步长与上限（64 KB = 4096 行，再多的行没有查看价值）。 */
const HEX_STEP = 4 * 1024;
const HEX_CAP = 64 * 1024;
/** 编辑全文的上限：textarea 里装几十 MB 会卡死，这种长度请另存为文件处理。 */
const EDIT_LIMIT = 4 * 1024 * 1024;
/** 在线预览大小上限：超过则只显示信息不渲染 <img>。 */
const MAX_RENDER_BYTES = 10 * 1024 * 1024;

const countLabel = (n: number) => `${n.toLocaleString("en-US")} 字符`;

/**
 * 单元格查看器（体验优化 7，由 V2.5 的 BLOB 查看器扩展而来）：完整内容在线读取
 * （列表里的 BLOB / 长文本只有预览），按内容提供 图片 / 文本 / JSON 美化 / 十六进制 / Base64 视图；
 * 支持复制、另存为、编辑全文（文本列）、从文件替换（BLOB 列）。
 */
export function CellViewerModal({
  connId,
  table,
  keyMap,
  column,
  columnType,
  kind,
  editable,
  onClose,
  onSaved,
}: CellViewerModalProps) {
  const [content, setContent] = useState<{ size: number; b64: string } | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  /** null = 自动选最合适的视图（图片 > 文本 > 十六进制）。 */
  const [view, setView] = useState<ViewKey | null>(null);
  const [textLimit, setTextLimit] = useState(TEXT_STEP);
  const [hexBytes, setHexBytes] = useState(HEX_STEP);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState("");
  // 重新读取（保存之后）时过期的响应丢弃
  const loadSeq = useRef(0);

  // keyMap 是父组件 Map 里的稳定对象，只在打开时取值，不列进依赖
  const load = useCallback(async () => {
    const seq = ++loadSeq.current;
    try {
      const result =
        kind === "blob"
          ? await api.getCellBlob(connId, table, keyMap, column)
          : await api.getCellText(connId, table, keyMap, column);
      if (loadSeq.current !== seq) return;
      setContent(result);
      setLoadError(null);
    } catch (err) {
      if (loadSeq.current !== seq) return;
      setLoadError(getErrorMessage(err));
    }
  }, [connId, table, column, kind]);

  useEffect(() => {
    setContent(null);
    setLoadError(null);
    setView(null);
    setTextLimit(TEXT_STEP);
    setHexBytes(HEX_STEP);
    setEditing(false);
    void load();
  }, [load]);

  const bytes = useMemo(() => (content ? decodeBase64(content.b64) : null), [content]);
  const image = content ? detectImageKind(content.b64) : null;
  const text = useMemo(() => {
    if (!bytes) return null;
    // 文本单元格按文本读；BLOB 里存的若是文本（JSON、日志）也提供文本视图
    return kind === "text" || (!image && looksLikeText(bytes)) ? bytesToText(bytes) : null;
  }, [bytes, kind, image]);
  const json = useMemo(() => (text !== null ? checkJson(text) : null), [text]);

  const tabs: { key: ViewKey; label: string }[] = [];
  if (image) tabs.push({ key: "image", label: `图片（${image.label}）` });
  if (text !== null) tabs.push({ key: "text", label: "文本" });
  if (json && json.kind !== "none") tabs.push({ key: "json", label: "JSON 美化" });
  if (bytes) tabs.push({ key: "hex", label: "十六进制" });
  if (kind === "blob") tabs.push({ key: "base64", label: "Base64" });
  const active: ViewKey = view && tabs.some((t) => t.key === view) ? view : (tabs[0]?.key ?? "hex");

  /** 文本列才能编辑全文（BLOB 列走"从文件替换"）；内容太大时 textarea 会卡死。 */
  const canEditFull = kind === "text" && editable && text !== null && text.length <= EDIT_LIMIT;
  const tooLargeToEdit = kind === "text" && editable && text !== null && text.length > EDIT_LIMIT;

  const copyAll = async () => {
    if (!content) return;
    try {
      await copyText(text !== null ? text : content.b64);
      toastSuccess(text !== null ? "已复制全文" : "已复制 Base64");
    } catch (err) {
      toastError(err);
    }
  };

  const saveToFile = async () => {
    if (!content) return;
    setBusy(true);
    try {
      const ext = image?.ext ?? (text !== null ? textExtension(text) : "bin");
      const path = await api.pickBlobSavePath(`${table}-${column}.${ext}`);
      if (!path) return;
      await api.writeFileBase64(path, content.b64);
      toastSuccess(`已保存 ${formatBytes(content.size)} 到 ${path}`);
    } catch (err) {
      toastError(err);
    } finally {
      setBusy(false);
    }
  };

  const replaceFromFile = async () => {
    setBusy(true);
    try {
      const path = await api.pickBlobOpenPath();
      if (!path) return;
      const file = await api.readFileBase64(path);
      await api.updateCell(connId, table, keyMap, column, {
        __kind: "blob",
        size: file.size,
        b64: file.b64,
      });
      toastSuccess(`已用 ${path} 替换单元格内容（${formatBytes(file.size)}）`);
      onSaved();
      onClose();
    } catch (err) {
      toastError(err);
    } finally {
      setBusy(false);
    }
  };

  const startEdit = () => {
    if (text === null) return;
    setDraft(text);
    setEditing(true);
  };

  const saveEdit = async () => {
    setBusy(true);
    try {
      await api.updateCell(connId, table, keyMap, column, parseCellValue(draft, columnType, false));
      toastSuccess("已保存");
      setEditing(false);
      onSaved();
      await load();
    } catch (err) {
      toastError(err);
    } finally {
      setBusy(false);
    }
  };

  const renderBody = () => {
    if (loadError) return <ErrorBanner message={loadError} />;
    if (!content || !bytes) return <p className="muted">读取单元格内容…</p>;

    if (editing) {
      return (
        <textarea
          className="cell-fulltext-editor"
          value={draft}
          spellCheck={false}
          wrap="off"
          autoFocus
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return;
            // Esc 只退出编辑，不关弹窗（弹窗的 Esc 关闭靠事件冒泡）
            if (e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              setEditing(false);
            } else if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) {
              e.preventDefault();
              void saveEdit();
            }
          }}
        />
      );
    }

    switch (active) {
      case "image":
        return content.size <= MAX_RENDER_BYTES ? (
          <div className="blob-image-wrap">
            <img className="blob-image" src={`data:${image?.mime};base64,${content.b64}`} alt={`${column} 图片预览`} />
          </div>
        ) : (
          <p className="muted">图片超过 10 MB，不在线渲染；可另存为文件查看。</p>
        );
      case "text": {
        const shown = text?.slice(0, textLimit) ?? "";
        return (
          <>
            <pre className="cell-fulltext">{shown || "（空）"}</pre>
            {text !== null && shown.length < text.length && (
              <button
                className="btn cell-view-more"
                onClick={() => setTextLimit(Math.min(text.length, textLimit * 2))}
              >
                显示更多（已显示 {countLabel(shown.length)} / 共 {countLabel(text.length)}）
              </button>
            )}
          </>
        );
      }
      case "json":
        return json?.kind === "pretty" ? (
          <pre className="cell-fulltext">{json.text}</pre>
        ) : (
          <p className="muted">
            内容超过 {formatBytes(JSON_PRETTY_LIMIT)}，不做 JSON 美化（界面会卡住）；可另存为文件后用专门的工具查看。
          </p>
        );
      case "hex": {
        const shownBytes = Math.min(bytes.length, hexBytes, HEX_CAP);
        const lines = hexDump(bytes, 0, Math.ceil(shownBytes / 16));
        return (
          <>
            <div className="cell-hex">
              {lines.map((line) => (
                <div key={line.offset} className="cell-hex-row">
                  <span className="cell-hex-offset">{line.offset}</span>
                  <span className="cell-hex-bytes">{line.hex}</span>
                  <span className="cell-hex-ascii">{line.ascii}</span>
                </div>
              ))}
            </div>
            {shownBytes < bytes.length &&
              (shownBytes < HEX_CAP ? (
                <button
                  className="btn cell-view-more"
                  onClick={() => setHexBytes(Math.min(HEX_CAP, hexBytes + HEX_STEP))}
                >
                  显示更多（已显示 {formatBytes(shownBytes)} / 共 {formatBytes(bytes.length)}）
                </button>
              ) : (
                <p className="muted small">只显示前 {formatBytes(HEX_CAP)}；完整内容请另存为文件。</p>
              ))}
          </>
        );
      }
      case "base64":
        return <pre className="blob-preview">{content.b64 || "(空)"}</pre>;
    }
  };

  const meta = content
    ? [
        `大小：${formatBytes(content.size)}`,
        kind === "blob" ? "BLOB" : "文本",
        image ? `识别为 ${image.label} 图片` : null,
        text !== null && kind === "text" ? `${text.split("\n").length} 行` : null,
      ]
        .filter(Boolean)
        .join(" · ")
    : null;

  return (
    <Modal
      title={`单元格查看 · ${column}`}
      onClose={onClose}
      width={760}
      footer={
        editing ? (
          <>
            <button className="btn" onClick={() => setEditing(false)} disabled={busy}>
              取消
            </button>
            <button className="btn primary" onClick={() => void saveEdit()} disabled={busy} title="Ctrl+Enter">
              保存
            </button>
          </>
        ) : (
          <>
            <button className="btn" onClick={onClose} disabled={busy}>
              关闭
            </button>
            <button
              className="btn"
              onClick={() => void copyAll()}
              disabled={busy || !content}
              title={text !== null ? "复制完整文本" : "复制 Base64 编码"}
            >
              <Copy size={13} /> 复制
            </button>
            <button
              className="btn"
              onClick={() => void saveToFile()}
              disabled={busy || !content}
              title="把完整内容保存到文件"
            >
              <FileDown size={13} /> 另存为…
            </button>
            {canEditFull && (
              <button className="btn" onClick={startEdit} disabled={busy} title="在多行编辑框里修改全文">
                <Pencil size={13} /> 编辑全文
              </button>
            )}
            {editable && kind === "blob" && (
              <button
                className="btn primary"
                onClick={() => void replaceFromFile()}
                disabled={busy}
                title="选择文件替换该单元格内容"
              >
                <FolderOpen size={13} /> 从文件替换…
              </button>
            )}
          </>
        )
      }
    >
      {meta && <p className="muted small">{meta}</p>}
      {tooLargeToEdit && !editing && (
        <p className="muted small">内容超过 {formatBytes(EDIT_LIMIT)}，不提供在线编辑；请另存为文件修改。</p>
      )}
      {tabs.length > 1 && !editing && (
        <div className="cell-view-tabs" role="tablist">
          {tabs.map((t) => (
            <button
              key={t.key}
              className={`cell-view-tab ${t.key === active ? "active" : ""}`}
              role="tab"
              aria-selected={t.key === active}
              onClick={() => setView(t.key)}
            >
              {t.label}
            </button>
          ))}
        </div>
      )}
      {renderBody()}
    </Modal>
  );
}
