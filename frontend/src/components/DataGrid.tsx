import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { isBlobMarker, isTruncatedMarker, type CellValue } from "../types";
import { parseCellValue } from "../utils/cellInput";
import { copyText } from "../utils/clipboard";
import { cellCopyText, rowsToTsv } from "../utils/gridCopy";
import { CellView } from "./CellView";

export interface GridSort {
  column: string;
  desc: boolean;
}

/** 超过该行数启用窗口化渲染：查询页结果集可设到百万行，全量建 DOM 会
 * 冻结 UI；表数据页 pageSize 上限 1000，恰好保持非窗口路径（编辑交互不变）。 */
const VIRTUAL_MIN_ROWS = 1000;
/** 视口外多渲染的行数，快速滚动时避免闪白。 */
const VIRTUAL_OVERSCAN = 12;
/** 单元格编辑框最多显示的行数（再多在框内滚动）。 */
const MAX_EDITOR_ROWS = 8;
/** 非窗口模式下按这个行高估算翻页键移动的行数。 */
const DEFAULT_ROW_HEIGHT = 28;

export interface EditingCell {
  rowKey: string;
  column: string;
}

/** 键盘光标：行、列在 rows / columns 里的下标（体验优化 4）。 */
interface GridCursor {
  row: number;
  col: number;
}

interface DataGridProps {
  columns: string[];
  columnTypes?: string[];
  rows: CellValue[][];
  /** 与 rows 等长的行键（用于选择与编辑定位） */
  rowKeys?: string[];
  showRowNumbers?: boolean;
  /** 行号偏移：分页时传 (页码-1)×每页行数，行号显示的是整表里的绝对序号（体验优化 9） */
  rowNumberOffset?: number;
  sort?: GridSort | null;
  onSort?: (column: string) => void;
  selectable?: boolean;
  selectedKeys?: Set<string>;
  onToggleSelect?: (key: string) => void;
  onToggleSelectAll?: () => void;
  editable?: boolean;
  editing?: EditingCell | null;
  onBeginEdit?: (rowKey: string, column: string) => void;
  onCommitEdit?: (rowKey: string, column: string, value: CellValue) => void;
  onCancelEdit?: () => void;
  isColumnEditable?: (column: string) => boolean;
  /** 点击 BLOB 单元格时打开查看器（V2.5）。 */
  onOpenBlob?: (rowKey: string, column: string) => void;
  /** 打开文本单元格的查看器（体验优化 7）：长文本的全文 / 多行编辑。 */
  onOpenText?: (rowKey: string, column: string) => void;
  /** 复制完成后的反馈：Ctrl+C 复制光标单元格，Ctrl+Shift+C 复制勾选的行。 */
  onCopy?: (message: string) => void;
  emptyText?: string;
}

function lineCount(text: string): number {
  return text.split("\n").length;
}

/** 编辑态单元格：Enter 提交、Esc 取消、NULL 开关。columnType 是列的声明类型，
 * 决定输入是否按数字回传（TEXT 列原样，见 utils/cellInput）。
 * 编辑框是多行文本（体验优化 4）：原值含换行时 Enter 换行、Ctrl+Enter 提交；
 * 否则 Enter 直接提交、Shift+Enter 换行——单行值的回车习惯不变，多行值不再吃掉换行。 */
function EditCell({
  initial,
  setNullInitial,
  columnType,
  onCommit,
  onCancel,
}: {
  initial: string;
  setNullInitial: boolean;
  columnType?: string;
  onCommit: (value: CellValue) => void;
  onCancel: () => void;
}) {
  const [text, setText] = useState(initial);
  const [isNull, setIsNull] = useState(setNullInitial);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const multiline = initial.includes("\n");

  useEffect(() => {
    inputRef.current?.focus();
    inputRef.current?.select();
  }, []);

  /** 提交/取消前把焦点交还网格：编辑器卸载后方向键可以接着用。 */
  const finish = (action: () => void) => {
    const grid = inputRef.current?.closest(".datagrid-wrap") as HTMLElement | null;
    grid?.focus({ preventScroll: true });
    action();
  };
  const commit = () => finish(() => onCommit(parseCellValue(text, columnType, isNull)));
  const cancel = () => finish(onCancel);

  return (
    <div className="cell-editor">
      <textarea
        ref={inputRef}
        rows={Math.min(MAX_EDITOR_ROWS, Math.max(1, lineCount(text)))}
        wrap="off"
        value={text}
        disabled={isNull}
        spellCheck={false}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          // 输入法组字中的按键不是对编辑器的操作（Enter 是确认候选词）
          if (e.nativeEvent.isComposing) return;
          if (e.key === "Enter" && (e.ctrlKey || e.metaKey || (!multiline && !e.shiftKey))) {
            e.preventDefault();
            commit();
          } else if (e.key === "Escape") {
            e.preventDefault();
            cancel();
          }
          e.stopPropagation();
        }}
      />
      <button
        className={`mini-toggle ${isNull ? "active" : ""}`}
        title="写入 NULL"
        onClick={() => setIsNull(!isNull)}
      >
        NULL
      </button>
      <button className="mini-toggle ok" title="提交（Enter 或 Ctrl+Enter）" onClick={commit}>
        ✓
      </button>
      <button className="mini-toggle" title="取消（Esc）" onClick={cancel}>
        ✕
      </button>
    </div>
  );
}

/** 通用只读/可编辑数据网格。 */
export function DataGrid({
  columns,
  columnTypes,
  rows,
  rowKeys,
  showRowNumbers = true,
  rowNumberOffset = 0,
  sort,
  onSort,
  selectable = false,
  selectedKeys,
  onToggleSelect,
  onToggleSelectAll,
  editable = false,
  editing,
  onBeginEdit,
  onCommitEdit,
  onCancelEdit,
  isColumnEditable,
  onOpenBlob,
  onOpenText,
  onCopy,
  emptyText = "暂无数据",
}: DataGridProps) {
  const allSelected =
    selectable && rowKeys !== undefined && rowKeys.length > 0 &&
    rowKeys.every((k) => selectedKeys?.has(k));


  // ---------- 窗口化渲染（大结果集） ----------
  const wrapRef = useRef<HTMLDivElement>(null);
  const [viewTop, setViewTop] = useState(0);
  const [viewH, setViewH] = useState(600);
  const [rowH, setRowH] = useState(28);
  const virtual = rows.length > VIRTUAL_MIN_ROWS;

  // 视口高度：滚动容器尺寸变化时重算
  useEffect(() => {
    const el = wrapRef.current;
    if (!el || !virtual) return;
    const ro = new ResizeObserver(() => setViewH(el.clientHeight));
    ro.observe(el);
    setViewH(el.clientHeight);
    return () => ro.disconnect();
  }, [virtual]);

  // 行高按实际渲染行测量（单元格 nowrap 单行，行高一致）：偏差超过
  // 0.5px 时校正，保证窗口定位与滚动条长度准确。
  // 测到 0 说明网格当前不可见（Tab 保活的隐藏页是 display:none），此时保持上次测得的
  // 行高——否则行高变 0 会让窗口切片为空，重新显示后没有行可测，网格永久空白
  useLayoutEffect(() => {
    const el = wrapRef.current;
    if (!el || !virtual) return;
    const tr = el.querySelector<HTMLTableRowElement>("tbody tr:not(.virt-spacer)");
    const measured = tr?.offsetHeight ?? 0;
    if (measured > 0 && Math.abs(measured - rowH) > 0.5) setRowH(measured);
  });

  const colCount = columns.length + (selectable || showRowNumbers ? 1 : 0);
  let start = 0;
  let end = rows.length;
  if (virtual) {
    start = Math.max(0, Math.min(rows.length - 1, Math.floor(viewTop / rowH) - VIRTUAL_OVERSCAN));
    end = Math.max(start + 1, Math.min(rows.length, Math.ceil((viewTop + viewH) / rowH) + VIRTUAL_OVERSCAN));
  }
  const visible = virtual ? rows.slice(start, end) : rows;

  const handleHeaderClick = (column: string) => {
    if (onSort) onSort(column);
  };

  // ---------- 键盘光标（体验优化 4）----------
  // 点击单元格或按方向键设定；Enter / F2 进入编辑，Ctrl+C 复制。数据翻页后行数变少时视为没有光标。
  const [cursor, setCursor] = useState<GridCursor | null>(null);
  const cur = cursor && cursor.row < rows.length && cursor.col < columns.length ? cursor : null;
  const rowKeyAt = (r: number) => rowKeys?.[r] ?? String(r);

  const columnEditable = (column: string) =>
    editable && Boolean(onBeginEdit) && (isColumnEditable ? isColumnEditable(column) : true);

  /** 打开查看器前把焦点交还网格：从单元格里的链接点开时焦点留在按钮上，
   * 查看器关掉后方向键会被"焦点在按钮里"的判断挡住。 */
  const focusGrid = () => wrapRef.current?.focus({ preventScroll: true });
  const openBlob = onOpenBlob
    ? (rowKey: string, column: string) => {
        focusGrid();
        onOpenBlob(rowKey, column);
      }
    : undefined;
  const openText = onOpenText
    ? (rowKey: string, column: string) => {
        focusGrid();
        onOpenText(rowKey, column);
      }
    : undefined;

  /** 进入单元格的"主操作"：BLOB 打开查看器（不能行内编辑），被截断的长文本也进查看器
   * （行内编辑框里只有预览，提交会把全文替换成预览片段），其余可编辑列进入编辑。 */
  const activateCell = (r: number, c: number) => {
    const cell = rows[r]?.[c];
    if (isBlobMarker(cell)) {
      openBlob?.(rowKeyAt(r), columns[c]);
    } else if (isTruncatedMarker(cell) && openText) {
      openText(rowKeyAt(r), columns[c]);
    } else if (columnEditable(columns[c])) {
      onBeginEdit?.(rowKeyAt(r), columns[c]);
    }
  };

  /** Shift+Enter：文本单元格打开查看器（全文 / 多行编辑全文），只读时也能看。
   * 只认字符串值与截断标记——后端按文本读取，数字等其他类型会报"不是文本"。 */
  const openTextAt = (r: number, c: number) => {
    const cell = rows[r]?.[c];
    if (typeof cell !== "string" && !isTruncatedMarker(cell)) return;
    openText?.(rowKeyAt(r), columns[c]);
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.nativeEvent.isComposing) return;
    const target = e.target as HTMLElement | null;
    // 焦点在表头、复选框、按钮、编辑器里时，导航类的按键各自处理（空格会切换复选框，
    // 别在网格层再切一次）；复制不受此限——刚勾完行就想 Ctrl+Shift+C 是常见顺序
    const inControl = Boolean(target?.closest("thead, input, button, textarea, select"));
    // 文本类控件里的 Ctrl+C 是复制选中的文本
    const inTextField = Boolean(target?.closest("textarea, select, input:not([type='checkbox'])"));

    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "c") {
      if (inTextField) return;
      // 用户拖选了单元格里的文本：交给浏览器复制选区
      const selection = window.getSelection();
      if (selection && !selection.isCollapsed) return;
      // Ctrl+C 复制光标单元格；Ctrl+Shift+C 复制勾选的行（没勾选时是光标所在行）
      const picked = e.shiftKey ? rows.filter((_, i) => selectedKeys?.has(rowKeyAt(i))) : [];
      if (e.shiftKey ? picked.length === 0 && !cur : !cur) return;
      e.preventDefault();
      const text = e.shiftKey
        ? rowsToTsv(columns, picked.length > 0 ? picked : cur ? [rows[cur.row]] : [])
        : cellCopyText(cur ? rows[cur.row]?.[cur.col] : undefined);
      void copyText(text).then(
        () => onCopy?.(e.shiftKey ? `已复制 ${Math.max(1, picked.length)} 行` : "已复制单元格"),
        (err: unknown) => onCopy?.(`复制失败：${err instanceof Error ? err.message : String(err)}`),
      );
      return;
    }
    if (inControl || editing) return;

    const key = e.key;
    const ctrl = e.ctrlKey || e.metaKey;
    const lastRow = rows.length - 1;
    const lastCol = columns.length - 1;
    const from = cur ?? { row: 0, col: 0 };
    const clampRow = (r: number) => Math.max(0, Math.min(lastRow, r));
    const clampCol = (c: number) => Math.max(0, Math.min(lastCol, c));
    // 翻页键按一屏的行数移动
    const pageRows = Math.max(
      1,
      Math.floor((wrapRef.current?.clientHeight ?? DEFAULT_ROW_HEIGHT * 20) / rowH) - 2,
    );
    let next: GridCursor | null = from;
    if (cur && key === "Enter" && !e.shiftKey) {
      activateCell(cur.row, cur.col);
      return;
    } else if (cur && key === "F2") {
      activateCell(cur.row, cur.col);
      return;
    } else if (cur && key === "Enter" && e.shiftKey) {
      if (!e.ctrlKey && !e.metaKey) {
        e.preventDefault();
        openTextAt(cur.row, cur.col);
      }
      return;
    } else if (cur && key === "Escape") {
      next = null;
    } else if (cur && key === " " && selectable && rowKeys) {
      e.preventDefault();
      onToggleSelect?.(rowKeyAt(cur.row));
      return;
    } else if (key === "ArrowUp") {
      next = { row: ctrl ? 0 : clampRow(from.row - 1), col: from.col };
    } else if (key === "ArrowDown") {
      next = { row: ctrl ? lastRow : clampRow(from.row + 1), col: from.col };
    } else if (key === "ArrowLeft") {
      next = { row: from.row, col: ctrl ? 0 : clampCol(from.col - 1) };
    } else if (key === "ArrowRight") {
      next = { row: from.row, col: ctrl ? lastCol : clampCol(from.col + 1) };
    } else if (key === "Home") {
      next = { row: ctrl ? 0 : from.row, col: 0 };
    } else if (key === "End") {
      next = { row: ctrl ? lastRow : from.row, col: lastCol };
    } else if (key === "PageUp" || key === "PageDown") {
      next = {
        row: clampRow(from.row + (key === "PageDown" ? pageRows : -pageRows)),
        col: from.col,
      };
    } else {
      return;
    }
    if (rows.length === 0 || columns.length === 0) return;
    e.preventDefault();
    setCursor(next);
  };

  // 光标移出可视区时滚动到可见：窗口化渲染下目标行还没渲染时，按行高直接定位
  useLayoutEffect(() => {
    if (!cursor) return;
    const el = wrapRef.current;
    if (!el) return;
    const cell = el.querySelector<HTMLElement>(`[data-cell="${cursor.row}:${cursor.col}"]`);
    if (!cell) {
      el.scrollTop = Math.max(0, cursor.row * rowH - el.clientHeight / 2);
      return;
    }
    const wrapRect = el.getBoundingClientRect();
    // 表头是 sticky 的，盖在滚动区顶部，要让开的不仅仅是滚动区上沿
    const headHeight = el.querySelector("thead")?.getBoundingClientRect().height ?? 0;
    const rect = cell.getBoundingClientRect();
    if (rect.top < wrapRect.top + headHeight) el.scrollTop -= wrapRect.top + headHeight - rect.top;
    else if (rect.bottom > wrapRect.bottom) el.scrollTop += rect.bottom - wrapRect.bottom;
    if (rect.left < wrapRect.left) el.scrollLeft -= wrapRect.left - rect.left;
    else if (rect.right > wrapRect.right) el.scrollLeft += rect.right - wrapRect.right;
  }, [cursor, rowH]);

  return (
    <div
      className="datagrid-wrap"
      ref={wrapRef}
      tabIndex={0}
      onKeyDown={handleKeyDown}
      onScroll={virtual ? (e) => setViewTop(e.currentTarget.scrollTop) : undefined}
    >
      <table className="datagrid">
        <thead>
          <tr>
            {(selectable || showRowNumbers) && (
              <th className={selectable && rowKeys ? "col-gutter selectable" : "col-gutter"}>
                {selectable && rowKeys ? (
                  <input
                    type="checkbox"
                    checked={allSelected}
                    onChange={() => onToggleSelectAll?.()}
                    aria-label="全选"
                  />
                ) : (
                  "#"
                )}
              </th>
            )}
            {columns.map((col, i) => {
              const sortable = Boolean(onSort);
              const isSorted = sort?.column === col;
              return (
                <th
                  key={col + i}
                  className={sortable ? "sortable" : ""}
                  title={columnTypes?.[i] ? `${col} : ${columnTypes[i]}` : col}
                  tabIndex={sortable ? 0 : undefined}
                  aria-sort={
                    isSorted ? (sort?.desc ? "descending" : "ascending") : undefined
                  }
                  onClick={() => handleHeaderClick(col)}
                  onKeyDown={(e) => {
                    if (sortable && (e.key === "Enter" || e.key === " ")) {
                      e.preventDefault();
                      e.stopPropagation();
                      handleHeaderClick(col);
                    }
                  }}
                >
                  <span className="th-inner">
                    {col}
                    {columnTypes?.[i] && (
                      <span className="th-type">{columnTypes[i].toLowerCase()}</span>
                    )}
                    {isSorted && (
                      <span className="sort-arrow">{sort?.desc ? "▼" : "▲"}</span>
                    )}
                  </span>
                </th>
              );
            })}
          </tr>
        </thead>
        <tbody>
          {rows.length === 0 && (
            <tr>
              <td colSpan={colCount} className="empty-cell">
                {emptyText}
              </td>
            </tr>
          )}
          {virtual && start > 0 && (
            <tr className="virt-spacer" aria-hidden="true">
              <td colSpan={colCount} style={{ height: start * rowH }} />
            </tr>
          )}
          {visible.map((row, vi) => {
            const r = start + vi;
            const rowKey = rowKeys?.[r] ?? String(r);
            const selected = selectedKeys?.has(rowKey) ?? false;
            // 行号是整表里的绝对序号（分页时带偏移），可勾选的行也照样显示
            const rowNumber = rowNumberOffset + r + 1;
            return (
              <tr key={rowKey} className={selected ? "selected" : ""}>
                {(selectable || showRowNumbers) && (
                  <td className={selectable && rowKeys ? "col-gutter selectable" : "col-gutter"}>
                    {selectable && rowKeys ? (
                      <>
                        <input
                          type="checkbox"
                          checked={selected}
                          onChange={() => onToggleSelect?.(rowKey)}
                          aria-label={`选择第 ${rowNumber} 行`}
                        />
                        {showRowNumbers && <span className="row-num">{rowNumber}</span>}
                      </>
                    ) : (
                      rowNumber
                    )}
                  </td>
                )}
                {row.map((cell, c) => {
                  const column = columns[c];
                  const isEditing =
                    editing !== null &&
                    editing !== undefined &&
                    editing.rowKey === rowKey &&
                    editing.column === column;
                  const canEdit = columnEditable(column);
                  const isCursor = cur !== null && cur.row === r && cur.col === c;
                  // BLOB 不能行内编辑：输入框里是 Base64 文本，回车提交会把 BLOB 替换成文本。
                  // 双击直接打开查看器（查看 / 另存 / 从文件替换）
                  const isBlob = isBlobMarker(cell);
                  // 被截断的长文本：主操作是进查看器看全文（能提供查看器时），行内编辑框里只有预览
                  const isTruncated = isTruncatedMarker(cell) && Boolean(openText);
                  if (isEditing) {
                    return (
                      <td
                        key={column + c}
                        data-cell={`${r}:${c}`}
                        className={isCursor ? "editing cursor" : "editing"}
                      >
                        <EditCell
                          initial={cellToText(cell)}
                          setNullInitial={cell === null}
                          columnType={columnTypes?.[c]}
                          onCommit={(value) => onCommitEdit?.(rowKey, column, value)}
                          onCancel={() => onCancelEdit?.()}
                        />
                      </td>
                    );
                  }
                  return (
                    <td
                      key={column + c}
                      data-cell={`${r}:${c}`}
                      className={
                        [canEdit && !isTruncated ? "editable" : "", isCursor ? "cursor" : ""].join(" ").trim() ||
                        undefined
                      }
                      onClick={() => setCursor({ row: r, col: c })}
                      onDoubleClick={() => activateCell(r, c)}
                      title={
                        isBlob
                          ? "双击或按 Enter 查看 BLOB"
                          : isTruncated
                            ? "双击或按 Enter 查看全文（可编辑全文）"
                            : canEdit
                              ? "双击或按 Enter 编辑；Shift+Enter 查看全文"
                              : undefined
                      }
                    >
                      <CellView
                        value={cell}
                        onOpen={
                          isBlob
                            ? openBlob && (() => openBlob(rowKey, column))
                            : openText && (() => openText(rowKey, column))
                        }
                      />
                    </td>
                  );
                })}
              </tr>
            );
          })}
          {virtual && end < rows.length && (
            <tr className="virt-spacer" aria-hidden="true">
              <td colSpan={colCount} style={{ height: (rows.length - end) * rowH }} />
            </tr>
          )}
        </tbody>
      </table>
    </div>
  );
}

function cellToText(cell: CellValue): string {
  if (cell === null || cell === undefined) return "";
  if (typeof cell === "object") {
    if ("__kind" in cell) {
      if (cell.__kind === "blob") return cell.b64 ?? "";
      if (cell.__kind === "bigint") return cell.str ?? "";
      return (cell as { value?: string }).value ?? "";
    }
  }
  return String(cell);
}
