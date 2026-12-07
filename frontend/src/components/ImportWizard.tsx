import { useEffect, useMemo, useRef, useState } from "react";
import { FileUp, Upload } from "lucide-react";
import * as api from "../api";
import { Modal } from "./Modal";
import { useConnectionsStore } from "../stores/connectionsStore";
import { useTabsStore } from "../stores/tabsStore";
import { toastError, toastSuccess, toastWarn } from "../stores/toastStore";
import { requiresImportMapping } from "../utils/importMapping";
import {
  COLUMN_TYPE_OPTIONS,
  CUSTOM_DELIM,
  DELIM_OPTIONS,
  ENCODING_OPTIONS,
  baseTableName,
  describeDelim,
  describeEncoding,
  resolveDelim,
  validateNewTable,
} from "../utils/importOptions";
import type {
  ColumnInfo,
  ImportColumnDef,
  ImportNewTable,
  ImportPreview,
  ImportRequest,
  SheetInfo,
} from "../types";

interface ImportWizardProps {
  /** 目标数据库连接（V2.1）。 */
  connId: string;
  onClose: () => void;
}

function isExcelPath(path: string): boolean {
  return /\.(xlsx|xlsm)$/i.test(path);
}

/** 导入目标：已有表（列映射）或新表（体验优化 3：按内容推断列类型）。 */
type ImportTarget = "existing" | "new";

/**
 * 数据导入向导（V1.2 CSV；V2.5 增加 Excel；体验优化 3 增加编码/分隔符选择与"导入到新表"）：
 * 选文件（Excel 先选工作表）→ 预览前 50 行 → 列映射或新表定义 → 事务导入。
 * 导入在后端单个事务中流式执行，任一行失败整体回滚；导入到新表时建表也在同一事务里。
 */
export function ImportWizard({ connId, onClose }: ImportWizardProps) {
  const schema = useConnectionsStore((s) => s.conns.find((c) => c.id === connId)?.schema ?? null);
  const refreshSchema = useConnectionsStore((s) => s.refreshSchema);
  const openTable = useTabsStore((s) => s.openTable);

  const [step, setStep] = useState<1 | 2>(1);
  const [path, setPath] = useState("");
  const [sheets, setSheets] = useState<SheetInfo[] | null>(null);
  const [sheet, setSheet] = useState("");
  const [preview, setPreview] = useState<ImportPreview | null>(null);
  const [hasHeader, setHasHeader] = useState(true);
  const [emptyAsNull, setEmptyAsNull] = useState(true);
  // CSV 选项：空串 = 自动识别，取值与后端一致；Excel 不涉及
  const [encoding, setEncoding] = useState("");
  const [delimChoice, setDelimChoice] = useState("");
  const [customDelim, setCustomDelim] = useState("");
  // 导入目标：库里已有表时默认导入已有表，否则默认建新表（只在首次渲染时决定）
  const [mode, setMode] = useState<ImportTarget>((schema?.tables?.length ?? 0) > 0 ? "existing" : "new");
  const [table, setTable] = useState("");
  const [newName, setNewName] = useState("");
  const [newCols, setNewCols] = useState<ImportColumnDef[]>([]);
  const [columns, setColumns] = useState<ColumnInfo[] | null>(null);
  /** 目标列名 -> 来源列下标（-1 = 不导入）。导入时反转为后端需要的 srcIndex -> 列名。 */
  const [targetToSrc, setTargetToSrc] = useState<Record<string, number>>({});
  const [busy, setBusy] = useState(false);

  // 影子表（虚拟表的内部表）不能作为导入目标：后端会拒绝写入
  const tables = useMemo(() => (schema?.tables ?? []).filter((t) => t.kind !== "shadow"), [schema]);
  const isExcel = isExcelPath(path);
  const csvEncoding = isExcel ? "" : encoding;
  const { delim: csvDelim, error: delimError } = resolveDelim(delimChoice, customDelim);
  const effectiveDelim = isExcel ? "" : csvDelim;

  // 预览过期守卫：选文件/切工作表/改选项连续触发时，慢的旧响应不得覆盖新响应
  const previewSeq = useRef(0);
  const loadPreview = async (p: string, s: string, header: boolean, enc: string, delim: string) => {
    const seq = ++previewSeq.current;
    setBusy(true);
    try {
      const result = await api.previewImport(p, s, header, enc, delim);
      if (previewSeq.current !== seq) return;
      setPreview(result);
      // 新表列定义跟随预览：表头或选项变了，建议的列名/类型也就变了
      setNewCols((result.inferred ?? []).map((c) => ({ name: c.name, type: c.type })));
    } catch (err) {
      if (previewSeq.current !== seq) return;
      setPreview(null);
      toastError(err);
    } finally {
      if (previewSeq.current === seq) setBusy(false);
    }
  };

  const pickFile = async () => {
    try {
      const p = await api.pickImportFile();
      if (!p) return;
      setPath(p);
      setPreview(null);
      setStep(1);
      setEncoding("");
      setDelimChoice("");
      setCustomDelim("");
      setNewName(baseTableName(p));
      if (isExcelPath(p)) {
        try {
          const list = await api.listSheets(p);
          setSheets(list);
          const first = list[0]?.name ?? "";
          setSheet(first);
          // 直接取一次预览；setSheet 还会触发下方 effect 再取一次，
          // 序号守卫保证同参数的重复请求结果一致、旧响应不覆盖新响应
          await loadPreview(p, first, hasHeader, "", "");
        } catch (err) {
          setSheets([]);
          setSheet("");
          toastError(err);
        }
      } else {
        setSheets(null);
        setSheet("");
        await loadPreview(p, "", hasHeader, encoding, effectiveDelim);
      }
    } catch (err) {
      toastError(err);
    }
  };

  // 「首行为列名」/ 工作表 / CSV 编码与分隔符变化后重新预览
  useEffect(() => {
    if (path) void loadPreview(path, sheet, hasHeader, csvEncoding, effectiveDelim);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hasHeader, sheet, encoding, delimChoice, customDelim]);

  // 进入第 2 步（已有表）：读取目标表结构并按列名自动匹配
  const goMapping = async () => {
    if (!preview) return;
    setBusy(true);
    try {
      const structure = await api.getTableStructure(connId, table);
      setColumns(structure.columns ?? []);
      const auto: Record<string, number> = {};
      for (const col of structure.columns ?? []) {
        const idx = (preview.columns ?? []).findIndex(
          (c) => c.toLowerCase() === col.name.toLowerCase(),
        );
        auto[col.name] = idx;
      }
      setTargetToSrc(auto);
      setStep(2);
    } catch (err) {
      toastError(err);
    } finally {
      setBusy(false);
    }
  };

  // 必须映射的只有 NOT NULL 且没有默认值的字段：导入引擎只写映射列，其余列由 INSERT 取默认值
  const notNullUnmapped = useMemo(() => {
    if (!columns) return [];
    return columns.filter((c) => (targetToSrc[c.name] ?? -1) < 0 && requiresImportMapping(c));
  }, [columns, targetToSrc]);

  // 新表：名字与列定义的即时校验（最终由后端把关）
  const nameTaken =
    mode === "new" && tables.some((t) => t.name.toLowerCase() === newName.trim().toLowerCase());
  const newTableError = validateNewTable(newName, newCols);

  const updateNewCol = (index: number, key: "name" | "type", value: string) => {
    setNewCols((prev) => prev.map((c, i) => (i === index ? { ...c, [key]: value } : c)));
  };

  const doImport = async () => {
    if (!preview) return;
    let req: ImportRequest;
    let target: string;
    if (mode === "new") {
      target = newName.trim();
      const newColumns: ImportColumnDef[] = newCols.map((c) => ({ name: c.name.trim(), type: c.type }));
      const problem = validateNewTable(target, newColumns);
      if (problem || nameTaken) {
        toastWarn(problem || `库里已经有名为 ${target} 的表、视图或其他对象`);
        return;
      }
      // 建表语句由后端按列定义生成；mapping/table 后端会按新表定义覆盖，这里给一致的值
      const newTable: ImportNewTable = { name: target, columns: newColumns };
      req = {
        path,
        sheet,
        table: target,
        hasHeader,
        mapping: newColumns.map((c) => c.name),
        emptyAsNull,
        encoding: csvEncoding,
        delim: effectiveDelim,
        newTable,
      };
    } else {
      target = table;
      // 反转映射：来源列下标 -> 目标列名
      const mapping: string[] = new Array(preview.columns?.length ?? 0).fill("");
      for (const [targetCol, srcIdx] of Object.entries(targetToSrc)) {
        if (srcIdx >= 0 && srcIdx < mapping.length) mapping[srcIdx] = targetCol;
      }
      if (!mapping.some((m) => m !== "")) {
        toastWarn("请至少映射一个列");
        return;
      }
      req = { path, sheet, table, hasHeader, mapping, emptyAsNull, encoding: csvEncoding, delim: effectiveDelim };
    }
    setBusy(true);
    try {
      const result = await api.importTable(connId, req);
      toastSuccess(`已导入 ${result.inserted} 行到 ${target}（耗时 ${result.elapsedMs} ms）`);
      await refreshSchema();
      openTable(connId, target);
      onClose();
    } catch (err) {
      toastError(err);
    } finally {
      setBusy(false);
    }
  };

  const srcColumns = preview?.columns ?? [];
  const noColumns = (preview?.columns?.length ?? 0) === 0;
  const stepTitle = step === 2 ? (mode === "new" ? " · 新表定义" : " · 列映射") : "";

  return (
    <Modal
      title={`导入数据（CSV / Excel）${stepTitle}`}
      onClose={onClose}
      width={720}
      footer={
        <>
          {step === 2 && (
            <button className="btn" onClick={() => setStep(1)} disabled={busy}>
              上一步
            </button>
          )}
          <button className="btn" onClick={onClose} disabled={busy}>
            取消
          </button>
          {step === 1 ? (
            <button
              className="btn primary"
              disabled={
                !path ||
                !preview ||
                busy ||
                !!delimError ||
                noColumns ||
                (mode === "existing" ? !table : !newName.trim() || nameTaken)
              }
              onClick={() => (mode === "existing" ? void goMapping() : setStep(2))}
            >
              下一步：{mode === "new" ? "定义新表" : "映射列"}
            </button>
          ) : (
            <button
              className="btn primary"
              disabled={
                busy || (mode === "existing" ? notNullUnmapped.length > 0 : !!newTableError || nameTaken)
              }
              onClick={() => void doImport()}
            >
              <Upload size={13} /> 开始导入
            </button>
          )}
        </>
      }
    >
      {step === 1 ? (
        <div className="import-step">
          <div className="import-file-row">
            <button className="btn" onClick={() => void pickFile()} disabled={busy}>
              <FileUp size={13} /> 选择文件
            </button>
            <span className="import-path" title={path}>
              {path || "未选择文件"}
            </span>
            {preview && preview.truncated && <span className="muted">仅预览前 50 行</span>}
          </div>

          {sheets && sheets.length > 0 && (
            <div className="import-target-row">
              <span>工作表：</span>
              <select value={sheet} onChange={(e) => setSheet(e.target.value)} disabled={busy}>
                {sheets.map((s) => (
                  <option key={s.name} value={s.name}>
                    {s.name}
                    {s.rows > 0 ? `（约 ${s.rows} 行）` : ""}
                  </option>
                ))}
              </select>
            </div>
          )}

          {/* CSV 才有编码与分隔符；预览会报告实际采用的值，选错了在下面的预览里一眼能看出来。
              这几个控件不在解析期间禁用：禁用会让刚改过值的下拉框丢焦点，连着按方向键调不下去；
              连续修改由 loadPreview 的序号守卫保证旧响应不覆盖新响应 */}
          {path && !isExcel && (
            <div className="import-target-row wrap">
              <span>编码：</span>
              <select value={encoding} onChange={(e) => setEncoding(e.target.value)}>
                {ENCODING_OPTIONS.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
              <span>分隔符：</span>
              <select value={delimChoice} onChange={(e) => setDelimChoice(e.target.value)}>
                {DELIM_OPTIONS.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
                <option value={CUSTOM_DELIM}>其他…</option>
              </select>
              {delimChoice === CUSTOM_DELIM && (
                <input
                  className="import-delim-input"
                  value={customDelim}
                  onChange={(e) => setCustomDelim(e.target.value)}
                  placeholder="1 个字符"
                  spellCheck={false}
                />
              )}
              {delimError ? (
                <span className="danger-reason">{delimError}</span>
              ) : (
                preview && (
                  <span className="muted">
                    编码 {describeEncoding(preview.encoding)} · 分隔符 {describeDelim(preview.delim)}
                  </span>
                )
              )}
            </div>
          )}

          <label className="import-option">
            <input
              type="checkbox"
              checked={hasHeader}
              onChange={(e) => setHasHeader(e.target.checked)}
              disabled={busy}
            />
            首行为列名
          </label>

          <div className="import-target-row wrap">
            <span>导入到：</span>
            <label className="import-option">
              <input
                type="radio"
                name="import-target"
                checked={mode === "existing"}
                onChange={() => setMode("existing")}
                disabled={busy || tables.length === 0}
              />
              已有表
            </label>
            <select
              value={table}
              onChange={(e) => setTable(e.target.value)}
              disabled={busy || mode !== "existing"}
            >
              <option value="">选择目标表…</option>
              {tables.map((t) => (
                <option key={t.name} value={t.name}>
                  {t.name}
                </option>
              ))}
            </select>
            <label className="import-option">
              <input
                type="radio"
                name="import-target"
                checked={mode === "new"}
                onChange={() => setMode("new")}
                disabled={busy}
              />
              新表
            </label>
            <input
              className="import-name-input"
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              placeholder="新表名"
              spellCheck={false}
              disabled={busy || mode !== "new"}
            />
            {nameTaken && <span className="danger-reason">库里已有同名的表或视图</span>}
          </div>

          {busy && <p className="muted">解析中…</p>}
          {preview && (
            <div className="import-preview">
              <table className="import-table">
                <thead>
                  <tr>
                    {srcColumns.map((c, i) => (
                      <th key={i}>{c}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {(preview.rows ?? []).slice(0, 20).map((row, i) => (
                    <tr key={i}>
                      {srcColumns.map((_, j) => (
                        <td key={j}>{row?.[j] ?? ""}</td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
              {(preview.rows?.length ?? 0) === 0 && (
                <p className="muted">文件没有数据行</p>
              )}
            </div>
          )}
        </div>
      ) : mode === "new" ? (
        <div className="import-step">
          <p className="muted">
            将创建新表 <strong>{newName.trim()}</strong> 并导入全部列。列名与类型按文件开头的内容推断，可以修改。
          </p>
          <label className="import-option">
            <input
              type="checkbox"
              checked={emptyAsNull}
              onChange={(e) => setEmptyAsNull(e.target.checked)}
              disabled={busy}
            />
            空单元格按 NULL 写入
          </label>
          {newTableError && <div className="notice">{newTableError}</div>}
          <table className="import-map-table">
            <thead>
              <tr>
                <th>来源列</th>
                <th>新表列名</th>
                <th>类型</th>
              </tr>
            </thead>
            <tbody>
              {srcColumns.map((src, i) => (
                <tr key={i}>
                  <td title={src}>{src}</td>
                  <td>
                    <input
                      value={newCols[i]?.name ?? ""}
                      onChange={(e) => updateNewCol(i, "name", e.target.value)}
                      spellCheck={false}
                      disabled={busy}
                    />
                  </td>
                  <td>
                    <select
                      value={newCols[i]?.type ?? "TEXT"}
                      onChange={(e) => updateNewCol(i, "type", e.target.value)}
                      disabled={busy}
                    >
                      {COLUMN_TYPE_OPTIONS.map((t) => (
                        <option key={t} value={t}>
                          {t}
                        </option>
                      ))}
                    </select>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="import-step">
          <p className="muted">
            为目标表的每个字段选择来源列（按列名自动匹配，可调整；「不导入」表示不写入该字段，有默认值的取默认值）。
          </p>
          <label className="import-option">
            <input
              type="checkbox"
              checked={emptyAsNull}
              onChange={(e) => setEmptyAsNull(e.target.checked)}
              disabled={busy}
            />
            空单元格按 NULL 写入
          </label>
          {notNullUnmapped.length > 0 && (
            <div className="notice">
              以下 NOT NULL 且无默认值的字段未映射，无法导入：{notNullUnmapped.map((c) => c.name).join("、")}
            </div>
          )}
          <table className="import-map-table">
            <thead>
              <tr>
                <th>目标字段</th>
                <th>类型</th>
                <th>来源列</th>
              </tr>
            </thead>
            <tbody>
              {(columns ?? []).map((col) => (
                <tr key={col.name}>
                  <td>
                    {col.name}
                    {col.primaryKey && <span className="pk-badge">PK</span>}
                    {col.notNull && !col.primaryKey && <span className="nn-badge">NOT NULL</span>}
                  </td>
                  <td className="muted">{col.type || "ANY"}</td>
                  <td>
                    <select
                      value={String(targetToSrc[col.name] ?? -1)}
                      onChange={(e) =>
                        setTargetToSrc((prev) => ({ ...prev, [col.name]: Number(e.target.value) }))
                      }
                      disabled={busy}
                    >
                      <option value="-1">不导入</option>
                      {srcColumns.map((c, i) => (
                        <option key={i} value={i}>
                          {c}
                        </option>
                      ))}
                    </select>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Modal>
  );
}
