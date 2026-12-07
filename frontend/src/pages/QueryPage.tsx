import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import CodeMirror, { Decoration, EditorView, type ReactCodeMirrorRef } from "@uiw/react-codemirror";
import { sql, SQLite } from "@codemirror/lang-sql";
import { oneDark } from "@codemirror/theme-one-dark";
import {
  Ban,
  Braces,
  Download,
  History,
  Play,
  Trash2,
  TriangleAlert,
} from "lucide-react";
import * as api from "../api";
import { getErrorMessage, isCancelledError } from "../api/errors";
import { DataGrid } from "../components/DataGrid";
import { ErrorBanner } from "../components/ErrorBanner";
import { Modal } from "../components/Modal";
import { useConnectionsStore } from "../stores/connectionsStore";
import { useTabsStore } from "../stores/tabsStore";
import { toastError, toastInfo, toastSuccess, toastWarn } from "../stores/toastStore";
import type {
  BatchResult,
  HistoryEntry,
  QueryResult,
  StatementPreview,
  Tab,
} from "../types";
import { clearHistory, loadHistory, saveHistoryEntry } from "../utils/history";
import { narrowRows } from "../utils/rows";
import { explainError } from "../utils/sqlError";
import { locateError } from "../utils/sqlLocate";
import { formatSql } from "../utils/sqlFormat";
import { statementAt } from "../utils/sqlTarget";
import { useResolvedTheme } from "../utils/theme";

/** 本次要执行的文本及其在编辑器里的起始位置：报错时据此把出错的词标出来。 */
type RunTarget = { text: string; start: number };

/** 执行范围：smart = 有选区执行选区、否则执行光标所在语句；all = 整个编辑器。 */
type RunScope = "smart" | "all";

/** SQL 查询页（文档 5.2 / 6.5）。支持多语句：分号拆分、事务执行、逐条结果（V1.2）。
 *  Ctrl+Enter 执行选区或光标所在语句，Ctrl+Shift+Enter 执行全部；报错时把出错的词
 *  在编辑器里标出来（near "X" 一类的消息按词回找）。 */
export function QueryPage({ tab, active }: { tab: Tab; active: boolean }) {
  const connId = tab.connId;
  const resolvedTheme = useResolvedTheme();
  const setTabSql = useTabsStore((s) => s.setTabSql);
  const refreshSchema = useConnectionsStore((s) => s.refreshSchema);
  const setInTransaction = useConnectionsStore((s) => s.setInTransaction);
  // SQL 页手动开启的事务（BEGIN 之后还没提交/回滚）：按连接算，同一连接的每个查询页签都显示
  const inTransaction = useConnectionsStore(
    (s) => s.conns.find((c) => c.id === connId)?.inTransaction ?? false,
  );

  // SQL 补全数据源（V2.3）：表/视图名 → 列名，随结构刷新重载
  const schemaVersion = useConnectionsStore(
    (s) => s.conns.find((c) => c.id === connId)?.schema,
  );
  const [completion, setCompletion] = useState<Record<string, string[]>>({});
  useEffect(() => {
    let alive = true;
    api
      .getCompletionSchema(connId)
      .then((m) => {
        if (alive && m) setCompletion(m);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [connId, schemaVersion]);
  const editorExtensions = useMemo(
    () => [
      sql({ dialect: SQLite, schema: completion }),
      // 代码编辑器不要拼写检查：标识符下面的红色波浪线看着像报错标记
      EditorView.contentAttributes.of({ spellcheck: "false" }),
    ],
    [completion],
  );

  const sqlText = tab.sql ?? "";
  const [result, setResult] = useState<QueryResult | null>(null);
  const [batch, setBatch] = useState<BatchResult | null>(null);
  const [batchGridIndex, setBatchGridIndex] = useState<number>(-1);
  /** 最近一次实际执行的 SQL：导出必须重放它而不是编辑器当前文本
   * （执行后再改编辑器，导出的应是界面上所展示的结果，审计 M-9） */
  const [executedSql, setExecutedSql] = useState<string | null>(null);
  const [running, setRunning] = useState(false);
  const [runningMs, setRunningMs] = useState(0);
  const [error, setError] = useState<string | null>(null);
  /** 出错词在编辑器里的位置；编辑文本一变就清除（位置已经不对了）。 */
  const [errorAt, setErrorAt] = useState<{ from: number; to: number } | null>(null);
  const [pendingDanger, setPendingDanger] = useState<{
    statements: StatementPreview[];
    target: RunTarget;
  } | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [history, setHistory] = useState<HistoryEntry[]>([]);
  const cancelRequested = useRef(false);
  // 执行中防重入：按钮 disabled 只挡鼠标，Ctrl+Enter 仍会触发，必须用 ref 挡住并发执行
  const runningRef = useRef(false);
  const editorRef = useRef<HTMLDivElement>(null);
  const cmRef = useRef<ReactCodeMirrorRef>(null);

  const setSql = (value: string) => {
    setTabSql(tab.id, value);
    setErrorAt(null);
  };

  // 出错词的高亮标记
  const errorExtension = useMemo(() => {
    if (!errorAt) return [];
    const mark = Decoration.mark({ class: "sql-error-token" });
    return EditorView.decorations.of(Decoration.set([mark.range(errorAt.from, errorAt.to)]));
  }, [errorAt]);
  // 合并后的扩展清单要保持引用稳定：执行中的计时器每 100ms 渲染一次，
  // 每次都换一个新数组会让编辑器不停重配置
  const extensions = useMemo(() => [editorExtensions, errorExtension], [editorExtensions, errorExtension]);

  // 执行中的实时计时（V1.2：取消反馈的一部分）
  useEffect(() => {
    if (!running) return;
    const started = Date.now();
    setRunningMs(0);
    const id = window.setInterval(() => setRunningMs(Date.now() - started), 100);
    return () => window.clearInterval(id);
  }, [running]);

  /** 取出执行目标：有选区执行选区，否则执行光标所在的语句（语句区间由后端按原文划定）；
   *  scope 为 all 时是整个编辑器。没有可执行的内容时返回 null。 */
  const pickTarget = useCallback(async (scope: RunScope): Promise<RunTarget | null> => {
    const view = cmRef.current?.view;
    const doc = view ? view.state.doc.toString() : sqlText;
    if (scope === "all") {
      const text = doc.trim();
      return text ? { text, start: doc.indexOf(text) } : null;
    }
    const selection = view?.state.selection.main;
    if (selection && !selection.empty) {
      const raw = doc.slice(selection.from, selection.to);
      const text = raw.trim();
      if (text) return { text, start: selection.from + raw.indexOf(text) };
    }
    const cursor = selection ? selection.from : doc.length;
    const span = statementAt(await api.statementSpans(doc), cursor, doc);
    if (!span) return null;
    const raw = doc.slice(span.start, span.end);
    return { text: raw.trim(), start: span.start };
  }, [sqlText]);

  /** 把出错的词在编辑器里标出来并滚过去。批量执行时先定位到失败的那条语句；
   *  消息里没有可定位的词（如 incomplete input）时只选中那段出错的文本。 */
  const revealError = useCallback(async (target: RunTarget, statementIndex: number | null, message: string) => {
    let base = target.start;
    let sql = target.text;
    if (statementIndex !== null) {
      try {
        const spans = await api.statementSpans(target.text);
        const span = spans[statementIndex];
        if (span) {
          base = target.start + span.start;
          sql = target.text.slice(span.start, span.end);
        }
      } catch {
        // 定位不到就只显示错误消息
      }
    }
    const view = cmRef.current?.view;
    const docLength = view ? view.state.doc.length : base + sql.length;
    const token = locateError(sql, message);
    const from = Math.min(base + (token ? token.start : 0), docLength);
    const to = Math.min(base + (token ? token.end : sql.length), docLength);
    if (token) setErrorAt({ from, to });
    view?.dispatch({
      selection: { anchor: from, head: Math.max(to, from) },
      effects: EditorView.scrollIntoView(from, { y: "center" }),
    });
    view?.focus();
  }, []);

  // statements 传入已预检的结果（tryRun 已查询过），避免每次执行重复一次 IPC 往返
  const run = useCallback(async (target: RunTarget, statements?: StatementPreview[]) => {
    if (runningRef.current) return;
    const text = target.text;
    setError(null);
    setErrorAt(null);
    setResult(null);
    setBatch(null);
    setBatchGridIndex(-1);
    runningRef.current = true;
    setRunning(true);
    cancelRequested.current = false;
    const startedAt = Date.now();
    try {
      const stmts = statements ?? (await api.previewSql(text));
      setExecutedSql(text);
      if (stmts.length > 1) {
        const batchResult = await api.executeSqlBatch(connId, text);
        setBatch(batchResult);
        saveHistoryEntry({ sql: text, at: startedAt, ok: batchResult.failedIndex < 0 });
        // 生成的绑定类型 items 可能为 null，统一收窄
        const items = batchResult.items ?? [];
        // 默认展示最后一条查询语句的结果
        for (let i = items.length - 1; i >= 0; i--) {
          if (items[i]?.isQuery && items[i]?.result) {
            setBatchGridIndex(i);
            break;
          }
        }
        const failed = batchResult.failedIndex >= 0 ? items[batchResult.failedIndex] : undefined;
        if (failed?.error) {
          void revealError(target, batchResult.failedIndex, failed.error);
        }
        if (items.some((it) => it != null && !it.isQuery)) {
          void refreshSchema(connId);
        }
      } else {
        const res = await api.executeSql(connId, text);
        setResult(res);
        // 执行结果带回"连接是否停在手动开启的事务里"（BEGIN / COMMIT / ROLLBACK 单条执行时变化）
        setInTransaction(connId, res.inTransaction);
        saveHistoryEntry({ sql: text, at: startedAt, ok: true });
        if (!res.isQuery || returningWrites(res)) {
          // 写入后刷新结构树；带 RETURNING 的写入按查询返回结果，但同样改了数据
          void refreshSchema(connId);
        }
      }
    } catch (err) {
      const msg = getErrorMessage(err);
      if (cancelRequested.current) {
        // 用户主动中止：不展示为错误
        toastInfo("查询已中止");
      } else {
        setError(msg);
        saveHistoryEntry({ sql: text, at: startedAt, ok: false });
        void revealError(target, null, msg);
      }
    } finally {
      runningRef.current = false;
      setRunning(false);
    }
  }, [refreshSchema, revealError]);

  /** 先预检危险语句再执行（文档 13.2）；多语句时逐条确认。 */
  const tryRun = useCallback(async (scope: RunScope) => {
    if (runningRef.current) return;
    let target: RunTarget | null;
    try {
      target = await pickTarget(scope);
    } catch (err) {
      toastError(err);
      return;
    }
    if (!target) {
      toastWarn(scope === "all" ? "SQL 不能为空" : "光标所在位置没有 SQL 语句");
      return;
    }
    let statements: StatementPreview[];
    try {
      statements = await api.previewSql(target.text);
    } catch (err) {
      toastError(err);
      return;
    }
    const dangerous = statements.filter((s) => s.dangerous);
    if (dangerous.length > 0) {
      setPendingDanger({ statements: dangerous, target });
      return;
    }
    void run(target, statements);
  }, [pickTarget, run]);

  // Ctrl+Enter 执行选区/光标所在语句，Ctrl+Shift+Enter 执行全部，Ctrl+L 清空（文档 5.2 快捷键）。
  // Tab 保活后所有查询页都常驻监听，只有激活页可以响应。
  // 监听挂在捕获阶段并阻止传播：CodeMirror 的默认键位把 Ctrl+Enter 绑成了"插入空行"，
  // 它在编辑器内先于冒泡到 window 的监听生效，不拦下就会先多出一个空行再执行。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!active || e.isComposing) return;
      if (e.ctrlKey && e.key === "Enter") {
        e.preventDefault();
        e.stopPropagation();
        void tryRun(e.shiftKey ? "all" : "smart");
      } else if (e.ctrlKey && (e.key === "l" || e.key === "L")) {
        e.preventDefault();
        e.stopPropagation();
        setSql("");
        setResult(null);
        setBatch(null);
        setError(null);
        setErrorAt(null);
        setExecutedSql(null);
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tab.id, active, tryRun]);

  const cancel = async () => {
    cancelRequested.current = true;
    try {
      await api.cancelQuery(connId);
      toastInfo("已发送中止请求，等待查询返回…");
    } catch (err) {
      toastError(err);
    }
  };

  /** 结束 SQL 页手动开启的事务：提交（COMMIT）或回滚（ROLLBACK）。 */
  const endTransaction = async (stmt: "COMMIT" | "ROLLBACK") => {
    try {
      const res = await api.executeSql(connId, stmt);
      setInTransaction(connId, res.inTransaction);
      toastSuccess(stmt === "COMMIT" ? "事务已提交" : "事务已回滚");
      if (stmt === "COMMIT") void refreshSchema(connId);
    } catch (err) {
      toastError(err);
      // 事务其实已经不在了（比如被 OR ROLLBACK 的语句连带回滚，或最外层保存点被 RELEASE）：
      // 报错说"没有打开的事务"，标记跟着清掉
      if (explainError(getErrorMessage(err)).summary.includes("没有打开的事务")) {
        setInTransaction(connId, false);
      }
    }
  };

  const format = () => {
    const formatted = formatSql(sqlText);
    if (formatted) setSql(formatted);
  };

  const exportResult = async (format: "csv" | "json" | "xlsx") => {
    if (batch) {
      toastWarn("多语句结果暂不支持导出，请单独执行要导出的查询");
      return;
    }
    if (!result) {
      toastWarn("请先执行查询后再导出");
      return;
    }
    if (!result.isQuery) {
      toastWarn("只有查询结果可以导出");
      return;
    }
    // 导出是重放 SQL：带 RETURNING 的写入重放一遍就再写一遍数据（后端同样会拒绝）
    if (returningWrites(result)) {
      toastWarn("带 RETURNING 的写入语句不能导出（重放会再次修改数据）；如需保存返回的行请直接查询表");
      return;
    }
    // 重放最近一次执行的 SQL（而非编辑器当前文本），保证导出内容与界面展示一致
    const sqlToExport = executedSql ?? sqlText.trim();
    try {
      const path = await api.pickExportPath("query-result", format);
      if (!path) return;
      const res = await api.exportQueryResult(connId, sqlToExport, format, path);
      toastSuccess(`已导出 ${res.rows} 行到 ${res.path}`);
      if ((res.truncated ?? 0) > 0) {
        toastInfo(
          `${res.truncated} 个单元格超出 Excel 单元格上限（32767 字符）已被截断，完整内容请改用 CSV / JSON 导出`,
        );
      }
    } catch (err) {
      // 从任务指示器中止的导出不是失败
      if (isCancelledError(err)) toastInfo(getErrorMessage(err));
      else toastError(err);
    }
  };

  const openHistory = () => {
    setHistory(loadHistory());
    setHistoryOpen(true);
  };

  const batchGridItem =
    batch && batchGridIndex >= 0 ? (batch.items ?? [])[batchGridIndex] : null;

  return (
    <div className="page query-page">
      <div className="query-editor-zone" ref={editorRef}>
        <div className="query-toolbar">
          <button
            className="btn primary"
            onClick={() => void tryRun("smart")}
            disabled={running}
            title="执行选中的 SQL；没有选区时执行光标所在语句（Ctrl+Enter）"
          >
            <Play size={13} /> 执行
          </button>
          <button
            className="btn"
            onClick={() => void tryRun("all")}
            disabled={running}
            title="执行编辑器里的全部语句（Ctrl+Shift+Enter）"
          >
            全部
          </button>
          <button className="btn" onClick={() => void cancel()} disabled={!running} title="中止当前查询">
            <Ban size={13} /> 中止
          </button>
          <button className="btn" onClick={format} title="格式化 SQL" disabled={running}>
            <Braces size={13} /> 格式化
          </button>
          <button
            className="btn"
            onClick={() => {
              setSql("");
              setResult(null);
              setBatch(null);
              setError(null);
              setErrorAt(null);
              setExecutedSql(null);
            }}
            title="清空（Ctrl+L）"
          >
            <Trash2 size={13} /> 清空
          </button>
          <button className="btn" onClick={openHistory} title="查询历史">
            <History size={13} /> 历史
          </button>
          <div className="spacer" />
          <button className="btn" onClick={() => void exportResult("csv")} title="导出查询结果为 CSV">
            <Download size={13} /> CSV
          </button>
          <button className="btn" onClick={() => void exportResult("json")} title="导出查询结果为 JSON">
            <Download size={13} /> JSON
          </button>
          <button className="btn" onClick={() => void exportResult("xlsx")} title="导出查询结果为 Excel">
            <Download size={13} /> XLSX
          </button>
        </div>
        <div className={`codemirror-host ${running ? "readonly" : ""}`}>
          <CodeMirror
            ref={cmRef}
            value={sqlText}
            onChange={setSql}
            extensions={extensions}
            theme={resolvedTheme === "dark" ? oneDark : "light"}
            editable={!running}
            basicSetup={{
              lineNumbers: true,
              highlightActiveLine: true,
              autocompletion: true,
              bracketMatching: true,
              closeBrackets: true,
            }}
            placeholder="输入 SQL；Ctrl+Enter 执行选区或光标所在语句，Ctrl+Shift+Enter 执行全部；多条语句以分号分隔，将包在事务中逐条执行"
            height="220px"
          />
        </div>
      </div>

      <div className="query-result-zone">
        <div className="query-status">
          {running && (
            <span className="running-badge">
              执行中… {(runningMs / 1000).toFixed(1)}s（Ctrl+Enter 执行中可点「中止」）
            </span>
          )}
          {batch && !running && (
            <span>
              共 {(batch.items ?? []).length} 条语句 · 总耗时 {batch.totalElapsedMs} ms
              {batch.failedIndex >= 0 ? (
                <span className="warn-text"> · 第 {batch.failedIndex + 1} 条失败，已回滚全部语句</span>
              ) : (
                " · 全部成功"
              )}
            </span>
          )}
          {!batch && result?.isQuery && (
            <span>
              返回 {(result.rows?.length ?? 0).toLocaleString()} 行
              {returningWrites(result) &&
                ` · 写入 ${result.truncated ? "≥" : ""}${result.rowsAffected.toLocaleString()} 行`}
              {" · 耗时 "}
              {result.elapsedMs} ms
              {result.truncated && (
                <span className="warn-text">（已达最大返回行数，结果被截断，可导出查看全部）</span>
              )}
            </span>
          )}
          {!batch && result && !result.isQuery && (
            <span>
              影响 {result.rowsAffected} 行
              {result.lastInsertId > 0 && ` · LastInsertID ${result.lastInsertId}`}
              {" · 耗时 "}
              {result.elapsedMs} ms
            </span>
          )}
          {!result && !batch && !running && <span className="muted">尚未执行查询</span>}
          {inTransaction && (
            <span className="tx-badge" role="status">
              <TriangleAlert size={13} />
              <span>
                事务进行中：SQL 页执行的 BEGIN 还没结束。这期间的修改尚未落盘，其他程序也写不了这个库
              </span>
              <button
                className="btn"
                onClick={() => void endTransaction("COMMIT")}
                disabled={running}
                title="执行 COMMIT，把事务里的修改落盘"
              >
                提交
              </button>
              <button
                className="btn"
                onClick={() => void endTransaction("ROLLBACK")}
                disabled={running}
                title="执行 ROLLBACK，撤销事务开始以来的全部修改"
              >
                回滚
              </button>
            </span>
          )}
        </div>

        {error && <ErrorBanner message={error} />}

        {batch && (
          <div className="batch-list">
            {(batch.items ?? []).map((item, i) => (
              <button
                key={i}
                className={`batch-item ${item.isQuery && item.result ? "clickable" : ""} ${
                  i === batchGridIndex ? "active" : ""
                } ${item.error ? "failed" : ""}`}
                onClick={() => item.isQuery && item.result && setBatchGridIndex(i)}
                title={item.sql}
              >
                <span className="batch-index">#{i + 1}</span>
                <span className="batch-kind">
                  {item.isQuery ? (returningWrites(item.result) ? "写入·返回" : "查询") : "写入"}
                </span>
                {item.error ? (
                  // 列表里放中文说明，鼠标悬停看原始消息
                  <span className="batch-summary error" title={item.error}>
                    失败：{explainError(item.error).summary}
                  </span>
                ) : (
                  <span className="batch-summary">
                    {item.isQuery
                      ? `${returningWrites(item.result) ? `写入 ${(item.result?.rowsAffected ?? 0).toLocaleString()} 行 · ` : ""}${item.result?.rows?.length ?? 0} 行${item.result?.truncated ? "（截断）" : ""}`
                      : `影响 ${item.rowsAffected} 行`}
                  </span>
                )}
                <code className="batch-sql">{sqlSnippet(item.sql)}</code>
              </button>
            ))}
          </div>
        )}

        <div className="query-grid">
          {batchGridItem?.result ? (
            <DataGrid
              columns={batchGridItem.result.columns ?? []}
              columnTypes={batchGridItem.result.columnTypes ?? undefined}
              rows={narrowRows(batchGridItem.result.rows)}
              onCopy={toastInfo}
              emptyText="该语句没有返回数据"
            />
          ) : result?.isQuery ? (
            <DataGrid
              columns={result.columns ?? []}
              columnTypes={result.columnTypes ?? undefined}
              rows={narrowRows(result.rows)}
              onCopy={toastInfo}
              emptyText="查询没有返回数据"
            />
          ) : (
            !error && <div className="empty-state">查询结果将显示在这里</div>
          )}
        </div>
      </div>

      {pendingDanger && (
        <Modal
          title="危险操作确认"
          onClose={() => setPendingDanger(null)}
          width={560}
          footer={
            <>
              <button className="btn" onClick={() => setPendingDanger(null)}>
                取消
              </button>
              <button
                className="btn danger"
                onClick={() => {
                  const pending = pendingDanger;
                  setPendingDanger(null);
                  if (pending) void run(pending.target, pending.statements);
                }}
              >
                仍然执行
              </button>
            </>
          }
        >
          <p className="confirm-message">
            以下 {pendingDanger.statements.length} 条语句属于危险操作，请确认后执行：
          </p>
          <ul className="danger-list">
            {pendingDanger.statements.map((s, i) => (
              <li key={i}>
                <code>{sqlSnippet(s.sql, 120)}</code>
                <span className="danger-reason">{s.reason}</span>
              </li>
            ))}
          </ul>
        </Modal>
      )}

      {historyOpen && (
        <Modal
          title="查询历史"
          onClose={() => setHistoryOpen(false)}
          width={640}
          footer={
            <>
              <button
                className="btn"
                onClick={() => {
                  clearHistory();
                  setHistory([]);
                }}
              >
                清空历史
              </button>
              <button className="btn primary" onClick={() => setHistoryOpen(false)}>
                关闭
              </button>
            </>
          }
        >
          {history.length === 0 ? (
            <p className="muted">暂无历史记录</p>
          ) : (
            <ul className="history-list">
              {history.map((h, i) => (
                <li key={i} className={`history-item ${h.ok ? "" : "failed"}`}>
                  <button
                    className="history-sql"
                    onClick={() => {
                      setSql(h.sql);
                      setHistoryOpen(false);
                    }}
                    title="点击载入到编辑器"
                  >
                    <code>{h.sql}</code>
                  </button>
                  <span className="history-meta">
                    {new Date(h.at).toLocaleString()} {h.ok ? "" : "· 出错"}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </Modal>
      )}
    </div>
  );
}

function sqlSnippet(sql: string, max = 60): string {
  const oneLine = sql.replace(/\s+/g, " ").trim();
  return oneLine.length > max ? oneLine.slice(0, max) + "…" : oneLine;
}

/** 带 RETURNING 的写入（INSERT/UPDATE/DELETE … RETURNING）按查询返回结果，但同样改了数据：
 *  后端把写入行数填在 rowsAffected（结果被截断时只是下界），普通查询为 0。 */
function returningWrites(result?: QueryResult | null): boolean {
  return (result?.rowsAffected ?? 0) > 0;
}
