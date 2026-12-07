import { useEffect, useState } from "react";
import * as api from "../api";
import { getErrorMessage } from "../api/errors";
import { Modal } from "./Modal";
import { ErrorBanner } from "./ErrorBanner";
import { toastError, toastSuccess } from "../stores/toastStore";
import type { ColumnInfo } from "../types";
import { cellInputValue, hasTextAffinity } from "../utils/cellInput";

/** 文本类字段的多行输入框最多显示的行数。 */
const MAX_INPUT_ROWS = 6;

interface InsertRowModalProps {
  connId: string;
  table: string;
  onClose: () => void;
  onInserted: () => void;
}

/** 文本类字段（TEXT 亲和或未声明类型）用多行输入框：单行 input 进不了换行（体验优化 4）。 */
function isTextInput(c: ColumnInfo): boolean {
  return hasTextAffinity(c.type) || !/(INT|REAL|FLOA|DOUB|NUMERIC|BOOL|DATE|TIME)/i.test(c.type ?? "");
}

/** 新增行表单（文档 6.4：自增主键可留空、支持 NULL）。 */
export function InsertRowModal({ connId, table, onClose, onInserted }: InsertRowModalProps) {
  const [columns, setColumns] = useState<ColumnInfo[] | null>(null);
  const [values, setValues] = useState<Record<string, string>>({});
  const [nulls, setNulls] = useState<Record<string, boolean>>({});
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    api
      .getTableStructure(connId, table)
      .then((s) => {
        setColumns(s.columns ?? []);
        const init: Record<string, string> = {};
        for (const c of s.columns ?? []) {
          init[c.name] = "";
        }
        setValues(init);
      })
      .catch((err) => setError(getErrorMessage(err)));
  }, [table]);

  /** INTEGER PRIMARY KEY 通常为自增列：留空由 SQLite 分配，也可以显式填写（体验优化 4）。 */
  const isAutoIncrement = (c: ColumnInfo) =>
    c.primaryKey && /integer/i.test(c.type);

  const submit = async () => {
    setSubmitting(true);
    setError(null);
    try {
      const payload: Record<string, unknown> = {};
      for (const c of columns ?? []) {
        const raw = values[c.name] ?? "";
        const text = raw.trim();
        // 自增主键留空：省略该列，让 SQLite 分配
        if (isAutoIncrement(c) && text === "") continue;
        if (nulls[c.name]) {
          if (!c.notNull) payload[c.name] = null;
          continue;
        }
        if (text === "") {
          if (c.notNull) {
            setError(`字段 "${c.name}" 为 NOT NULL，请填写值`);
            setSubmitting(false);
            return;
          }
          continue; // 空文本且允许 NULL：省略，交给默认值
        }
        // TEXT 列原样回传（首尾空白与前导零都是数据），其余列按字面样式识别数字
        payload[c.name] = cellInputValue(raw, c.type);
      }
      await api.insertRow(connId, table, payload);
      toastSuccess("已插入 1 行");
      onInserted();
      onClose();
    } catch (err) {
      setError(getErrorMessage(err));
      toastError(err);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      title={`向 "${table}" 插入新行`}
      onClose={onClose}
      width={560}
      footer={
        <>
          <button className="btn" onClick={onClose}>
            取消
          </button>
          <button className="btn primary" disabled={submitting || !columns} onClick={() => void submit()}>
            {submitting ? "插入中…" : "插入"}
          </button>
        </>
      }
    >
      {error && <ErrorBanner message={error} />}
      {!columns ? (
        <p className="muted">加载字段中…</p>
      ) : (
        <div className="insert-form">
          {columns.map((c) => (
            <div key={c.name} className="insert-row">
              <label className="insert-label" title={c.type}>
                <span className="insert-col-name">{c.name}</span>
                <span className="insert-col-type">
                  {c.type || "ANY"}
                  {c.primaryKey ? " · PK" : ""}
                  {c.notNull ? " · NOT NULL" : ""}
                  {isAutoIncrement(c) ? " · 自增（留空自动生成）" : ""}
                </span>
              </label>
              {isTextInput(c) ? (
                <textarea
                  rows={Math.min(MAX_INPUT_ROWS, Math.max(1, (values[c.name] ?? "").split("\n").length))}
                  wrap="off"
                  spellCheck={false}
                  value={values[c.name] ?? ""}
                  disabled={nulls[c.name] || undefined}
                  placeholder={isAutoIncrement(c) ? "留空则自动生成" : ""}
                  onChange={(e) => setValues((v) => ({ ...v, [c.name]: e.target.value }))}
                />
              ) : (
                <input
                  value={values[c.name] ?? ""}
                  disabled={nulls[c.name] || undefined}
                  placeholder={isAutoIncrement(c) ? "留空则自动生成" : ""}
                  onChange={(e) => setValues((v) => ({ ...v, [c.name]: e.target.value }))}
                />
              )}
              <label className="null-toggle" title="写入 NULL">
                <input
                  type="checkbox"
                  disabled={c.notNull || isAutoIncrement(c)}
                  checked={nulls[c.name] ?? false}
                  onChange={(e) => setNulls((n) => ({ ...n, [c.name]: e.target.checked }))}
                />
                NULL
              </label>
            </div>
          ))}
        </div>
      )}
    </Modal>
  );
}
