import { useEffect, useRef, useState, type MouseEvent, type ReactNode } from "react";
import {
  ArrowRightLeft,
  ChevronDown,
  ChevronRight,
  Database,
  Eye,
  Info,
  KeyRound,
  Pencil,
  Plus,
  Search,
  Table2,
  Trash2,
  X,
  Zap,
} from "lucide-react";
import * as api from "../api";
import { useActiveConn, useConnectionsStore } from "../stores/connectionsStore";
import { useTabsStore } from "../stores/tabsStore";
import { toastError } from "../stores/toastStore";
import { ContextMenu } from "./ContextMenu";
import { CreateTableModal } from "./CreateTableModal";
import { CreateIndexModal } from "./CreateIndexModal";
import { DdlModal } from "./DdlModal";
import { Modal } from "./Modal";
import { useTableOpFlow } from "./TableOpFlow";
import { TransferWizard } from "./TransferWizard";
import { ViewDesignerModal } from "./ViewDesignerModal";
import { pendingColumnNames } from "../utils/treeColumns";
import type { ColumnInfo, IndexInfo, TableInfo, TableOp, TriggerInfo, ViewOpPreview } from "../types";

interface DdlView {
  title: string;
  sql: string;
  meta?: string;
  deleteLabel?: string;
  onDelete?: () => Promise<void>;
}

/** 左侧数据库对象树：表/视图/索引/触发器，支持新建表与结构操作（V2.0）。
 *  体验优化 5：搜索框（按名字过滤，满 2 个字符后连列名一起搜）、表/视图节点可展开看字段、
 *  虚拟表的影子表折叠进只读分区。 */
export function SchemaTree() {
  const conn = useActiveConn();
  const info = conn?.info ?? null;
  const schema = conn?.schema ?? null;
  const refreshSchema = useConnectionsStore((s) => s.refreshSchema);
  const connId = conn?.id ?? "";
  const openTable = useTabsStore((s) => s.openTable);
  const openStructure = useTabsStore((s) => s.openStructure);
  const renameTableTabs = useTabsStore((s) => s.renameTableTabs);
  const closeTableTabs = useTabsStore((s) => s.closeTableTabs);

  const [sections, setSections] = useState<Record<string, boolean>>({
    tables: true,
    views: true,
    shadows: false,
    indexes: false,
    triggers: false,
  });
  const [createOpen, setCreateOpen] = useState(false);
  const [createIndexFor, setCreateIndexFor] = useState<string | null>(null);
  const [ddlView, setDdlView] = useState<DdlView | null>(null);
  /** shadow 为真表示右键的是影子表：菜单里只有浏览类操作。 */
  const [menu, setMenu] = useState<{ x: number; y: number; table: string; shadow?: boolean } | null>(null);
  /** 视图设计器（V3.0）：view 为空是新建，非空是编辑指定视图。 */
  const [viewDesigner, setViewDesigner] = useState<{ view?: string } | null>(null);
  const [viewMenu, setViewMenu] = useState<{ x: number; y: number; view: string } | null>(null);
  const [dropViewConfirm, setDropViewConfirm] = useState<{ view: string; preview: ViewOpPreview } | null>(null);
  const [dropViewBusy, setDropViewBusy] = useState(false);
  /** 跨连接传输向导（V3.0）：要传输的源表。 */
  const [transferTable, setTransferTable] = useState<string | null>(null);
  /** 搜索框：按名字过滤表、视图与影子表。 */
  const [filter, setFilter] = useState("");
  /** 展开看字段的对象 → 是否展开。 */
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  /** 各对象的字段：展开时按需取，结构刷新后作废重取。null 表示这一轮取失败（不反复重试）。 */
  const [columnsByTable, setColumnsByTable] = useState<Record<string, ColumnInfo[] | null>>({});
  /** 按列名搜索的命中：对象 → 匹配的列名。 */
  const [columnHits, setColumnHits] = useState<Record<string, string[]>>({});
  /** 各对象最近一次字段请求的序号。结构刷新或重试会再发一次请求，在途的旧响应回来后序号对不上，据此丢弃。 */
  const columnReq = useRef<Record<string, number>>({});

  const writable = !!info && !info.readOnly;
  const query = filter.trim().toLowerCase();
  const searching = query !== "";

  const flow = useTableOpFlow({
    connId,
    onApplied: (op: TableOp) => {
      void refreshSchema(connId);
      if (op.kind === "renameTable" && op.newName) renameTableTabs(connId, op.table, op.newName);
      if (op.kind === "dropTable") closeTableTabs(connId, op.table);
    },
  });

  // 换库后搜索词、展开状态与列命中都不再有意义；上一个库里在途的字段请求也一并作废
  useEffect(() => {
    setFilter("");
    setExpanded({});
    setColumnHits({});
    columnReq.current = {};
  }, [connId]);

  // 结构刷新后字段缓存作废（表可能被改过）。还展开着的对象由下面的 effect 补取一次——
  // 之前只清不取，已展开的表会永远停在"加载字段中…"。
  useEffect(() => {
    setColumnsByTable({});
  }, [schema, connId]);

  const loadColumns = (name: string) => {
    const seq = (columnReq.current[name] ?? 0) + 1;
    columnReq.current[name] = seq;
    api
      .getTableColumns(connId, name)
      .then((cols) => {
        if (columnReq.current[name] !== seq) return; // 期间刷新过结构或又重试了一次
        setColumnsByTable((prev) => ({ ...prev, [name]: cols }));
      })
      .catch((err) => {
        if (columnReq.current[name] !== seq) return;
        toastError(err);
        setColumnsByTable((prev) => ({ ...prev, [name]: null }));
      });
  };

  // 不变量：展开着的对象都有字段数据（缓存里没记录就取，取失败的记成 null）。
  // loadColumns 只用到 connId 和 ref/setter，所以依赖里列这几项就够了
  useEffect(() => {
    for (const name of pendingColumnNames(expanded, columnsByTable)) loadColumns(name);
  }, [expanded, columnsByTable, connId, schema]);

  const toggleExpand = (name: string) => setExpanded((prev) => ({ ...prev, [name]: !prev[name] }));

  /** 字段加载失败后重试：把失败记录抹掉，上面的 effect 会再取一次。 */
  const retryColumns = (name: string) =>
    setColumnsByTable((prev) => {
      const next = { ...prev };
      delete next[name];
      return next;
    });

  // 按列名搜索：输入防抖；过期的响应（搜索词又变了、库换了）丢弃
  useEffect(() => {
    const text = filter.trim();
    if (text.length < 2) {
      setColumnHits({});
      return;
    }
    let alive = true;
    const timer = window.setTimeout(() => {
      api
        .searchColumns(connId, text)
        .then((hits) => {
          if (!alive) return;
          const grouped: Record<string, string[]> = {};
          for (const h of hits) (grouped[h.table] ??= []).push(h.column);
          setColumnHits(grouped);
        })
        .catch(() => {
          if (alive) setColumnHits({});
        });
    }, 200);
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [connId, filter, schema]);

  if (!info || !schema) return null;

  const toggle = (key: string) => setSections((s) => ({ ...s, [key]: !s[key] }));

  const viewTrigger = (tr: TriggerInfo) => {
    setDdlView({
      title: `触发器 · ${tr.name}`,
      sql: tr.sql || "",
      meta: `所属表：${tr.table}`,
      deleteLabel: "删除触发器",
      onDelete: writable
        ? async () => {
            await api.dropTrigger(connId, tr.name);
            await refreshSchema();
          }
        : undefined,
    });
  };

  const viewIndex = (idx: IndexInfo) => {
    const manual = !!idx.sql;
    setDdlView({
      title: `索引 · ${idx.name}`,
      sql: idx.sql || "",
      meta: `所属表：${idx.table}${manual ? "" : "（该索引由表约束自动创建）"}`,
      deleteLabel: "删除索引",
      onDelete:
        writable && manual
          ? async () => {
              await api.dropIndex(connId, idx.name);
              await refreshSchema();
            }
          : undefined,
    });
  };

  /** 删除视图：先预检（含引用警告）再确认执行。 */
  const confirmDropView = async (view: string) => {
    try {
      const preview = await api.previewDropView(connId, view);
      if (preview.blocked) {
        toastError(preview.blocked);
        return;
      }
      setDropViewConfirm({ view, preview });
    } catch (err) {
      toastError(err);
    }
  };

  const doDropView = async () => {
    if (!dropViewConfirm) return;
    setDropViewBusy(true);
    try {
      await api.dropView(connId, dropViewConfirm.view);
      closeTableTabs(connId, dropViewConfirm.view);
      setDropViewConfirm(null);
      await refreshSchema(connId);
    } catch (err) {
      toastError(err);
    } finally {
      setDropViewBusy(false);
    }
  };

  const allTables = schema.tables ?? [];
  // 影子表（FTS / R-Tree 等虚拟表的内部表）折叠进单独的只读分区
  const regularTables = allTables.filter((t) => t.kind !== "shadow");
  const shadows = allTables.filter((t) => t.kind === "shadow");
  const allViews = schema.views ?? [];
  // 搜索：名字匹配，或者（表与视图）有列名命中的对象也列出来
  const nameMatch = (name: string) =>
    !searching || name.toLowerCase().includes(query) || columnHits[name] !== undefined;
  const shownTables = regularTables.filter((t) => nameMatch(t.name));
  const shownViews = allViews.filter((v) => nameMatch(v.name));
  const shownShadows = shadows.filter((t) => !searching || t.name.toLowerCase().includes(query));

  /** 表或视图的节点：展开箭头 + 对象 + （表）结构按钮；展开后列出字段。 */
  const objectNode = (
    obj: TableInfo,
    icon: "table" | "view",
    structureTitle: string,
    onContextMenu: (e: MouseEvent) => void,
  ) => {
    const open = !!expanded[obj.name];
    const cols = columnsByTable[obj.name];
    const hits = columnHits[obj.name];
    return (
      <div key={obj.name}>
        <div className="tree-item-row has-expander" onContextMenu={onContextMenu}>
          <button
            className="tree-expander"
            title={open ? "收起字段" : "展开字段"}
            aria-expanded={open}
            onClick={() => toggleExpand(obj.name)}
          >
            {open ? <ChevronDown size={11} /> : <ChevronRight size={11} />}
          </button>
          <button
            className="tree-item"
            onClick={() => openTable(connId, obj.name)}
            title={`浏览 ${obj.name}`}
          >
            {icon === "table" ? (
              <Table2 size={13} className="tree-item-icon" />
            ) : (
              <Eye size={13} className="tree-item-icon dim" />
            )}
            <span className="tree-item-label">{obj.name}</span>
            {obj.kind === "virtual" && <span className="tree-badge">虚拟</span>}
          </button>
          <button
            className="icon-btn tree-item-action"
            onClick={() => openStructure(connId, obj.name)}
            title={structureTitle}
          >
            <Info size={12} />
          </button>
        </div>
        {hits && hits.length > 0 && (
          <div className="tree-column-hits">
            列：{hits.slice(0, 4).join("、")}
            {hits.length > 4 ? ` 等 ${hits.length} 个` : ""}
          </div>
        )}
        {open && (
          <div className="tree-columns">
            {cols === undefined ? (
              <div className="tree-empty">加载字段中…</div>
            ) : cols === null ? (
              <button className="tree-empty tree-retry" onClick={() => retryColumns(obj.name)}>
                字段加载失败，点击重试
              </button>
            ) : cols.length === 0 ? (
              <div className="tree-empty">（没有字段）</div>
            ) : (
              cols.map((c) => (
                <div
                  key={c.cid}
                  className="tree-column"
                  title={`${c.name} ${c.type}${c.primaryKey ? " · PRIMARY KEY" : ""}`}
                >
                  <span className="tree-column-name">
                    {c.name}
                    {c.primaryKey && <span className="tree-badge pk">PK</span>}
                  </span>
                  <span className="tree-column-type">{c.type || "ANY"}</span>
                </div>
              ))
            )}
          </div>
        )}
      </div>
    );
  };

  return (
    <aside className="schema-tree">
      <div className="tree-root" title={info.path}>
        <Database size={14} className="tree-root-icon" />
        <span className="tree-root-name">{info.fileName}</span>
      </div>

      <div className="tree-search">
        <Search size={12} className="tree-search-icon" />
        <input
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="搜索表、视图、列名"
          spellCheck={false}
          aria-label="搜索数据库对象"
        />
        {filter && (
          <button
            className="icon-btn tree-search-clear"
            title="清除搜索"
            aria-label="清除搜索"
            onClick={() => setFilter("")}
          >
            <X size={13} />
          </button>
        )}
      </div>

      <Section
        title="表"
        count={searching ? shownTables.length : regularTables.length}
        open={searching ? shownTables.length > 0 : sections.tables}
        onToggle={() => toggle("tables")}
        action={
          writable ? (
            <button
              className="icon-btn tree-item-action"
              title="新建表"
              onClick={() => setCreateOpen(true)}
            >
              <Plus size={12} />
            </button>
          ) : undefined
        }
      >
        {shownTables.map((t) =>
          objectNode(t, "table", `查看 ${t.name} 结构`, (e) => {
            e.preventDefault();
            setMenu({ x: e.clientX, y: e.clientY, table: t.name });
          }),
        )}
        {shownTables.length === 0 && (
          <div className="tree-empty">{searching ? "没有匹配的表" : "（无表）"}</div>
        )}
      </Section>

      <Section
        title="视图"
        count={searching ? shownViews.length : allViews.length}
        open={searching ? shownViews.length > 0 : sections.views}
        onToggle={() => toggle("views")}
        action={
          writable ? (
            <button
              className="icon-btn tree-item-action"
              title="新建视图"
              onClick={() => setViewDesigner({})}
            >
              <Plus size={12} />
            </button>
          ) : undefined
        }
      >
        {shownViews.map((v) =>
          objectNode(v, "view", `查看 ${v.name} 定义`, (e) => {
            e.preventDefault();
            setViewMenu({ x: e.clientX, y: e.clientY, view: v.name });
          }),
        )}
        {shownViews.length === 0 && (
          <div className="tree-empty">{searching ? "没有匹配的视图" : "（无视图）"}</div>
        )}
      </Section>

      {shadows.length > 0 && (
        <Section
          title="影子表"
          count={shownShadows.length}
          open={searching ? shownShadows.length > 0 : sections.shadows}
          onToggle={() => toggle("shadows")}
        >
          <div className="tree-section-note">
            虚拟表（FTS / R-Tree 等）的内部表，由虚拟表自己维护，只能浏览。
          </div>
          {shownShadows.map((t) => (
            <div
              key={t.name}
              className="tree-item-row"
              onContextMenu={(e) => {
                e.preventDefault();
                setMenu({ x: e.clientX, y: e.clientY, table: t.name, shadow: true });
              }}
            >
              <button
                className="tree-item"
                onClick={() => openTable(connId, t.name)}
                title={`浏览 ${t.name}（影子表，只读）`}
              >
                <Table2 size={13} className="tree-item-icon dim" />
                <span className="tree-item-label">{t.name}</span>
              </button>
              <button
                className="icon-btn tree-item-action"
                onClick={() => openStructure(connId, t.name)}
                title={`查看 ${t.name} 结构`}
              >
                <Info size={12} />
              </button>
            </div>
          ))}
        </Section>
      )}

      <Section
        title="索引"
        count={schema.indexes?.length ?? 0}
        open={sections.indexes}
        onToggle={() => toggle("indexes")}
      >
        {(schema.indexes ?? []).map((i) => (
          <div key={i.name} className="tree-item-row">
            <button
              className="tree-item static"
              style={{ width: "100%" }}
              onClick={() => viewIndex(i)}
              title={i.sql || `${i.name}（自动索引）`}
            >
              <KeyRound size={13} className="tree-item-icon dim" />
              <span className="tree-item-label">{i.name}</span>
              {i.table && <span className="tree-item-sub">{i.table}</span>}
            </button>
          </div>
        ))}
        {(schema.indexes?.length ?? 0) === 0 && <div className="tree-empty">（无索引）</div>}
      </Section>

      <Section
        title="触发器"
        count={schema.triggers?.length ?? 0}
        open={sections.triggers}
        onToggle={() => toggle("triggers")}
      >
        {(schema.triggers ?? []).map((tr) => (
          <div key={tr.name} className="tree-item-row">
            <button
              className="tree-item static"
              style={{ width: "100%" }}
              onClick={() => viewTrigger(tr)}
              title={tr.sql || tr.name}
            >
              <Zap size={13} className="tree-item-icon dim" />
              <span className="tree-item-label">{tr.name}</span>
              <span className="tree-item-sub">{tr.table}</span>
            </button>
          </div>
        ))}
        {(schema.triggers?.length ?? 0) === 0 && <div className="tree-empty">（无触发器）</div>}
      </Section>

      {menu && (
        <ContextMenu
          x={menu.x}
          y={menu.y}
          onClose={() => setMenu(null)}
          items={[
            { label: "浏览数据", onClick: () => openTable(connId, menu.table) },
            { label: "查看结构", onClick: () => openStructure(connId, menu.table) },
            // 影子表只读：结构操作与导入式的写入都会让虚拟表损坏，菜单里不给入口
            ...(menu.shadow
              ? []
              : [
                  {
                    label: "新建索引",
                    icon: <Plus size={13} />,
                    disabled: !writable,
                    onClick: () => setCreateIndexFor(menu.table),
                  },
                  {
                    // 源库只读也能传输：传输只读取源表
                    label: "传输到其他库…",
                    icon: <ArrowRightLeft size={13} />,
                    onClick: () => setTransferTable(menu.table),
                  },
                  {
                    label: "重命名表",
                    icon: <Pencil size={13} />,
                    disabled: !writable,
                    onClick: () => flow.beginRenameTable(menu.table),
                  },
                  {
                    label: "删除表",
                    icon: <Trash2 size={13} />,
                    danger: true,
                    disabled: !writable,
                    onClick: () => flow.confirmDropTable(menu.table),
                  },
                ]),
          ]}
        />
      )}

      {viewMenu && (
        <ContextMenu
          x={viewMenu.x}
          y={viewMenu.y}
          onClose={() => setViewMenu(null)}
          items={[
            { label: "浏览数据", onClick: () => openTable(connId, viewMenu.view) },
            { label: "查看定义", onClick: () => openStructure(connId, viewMenu.view) },
            {
              label: "编辑视图",
              icon: <Pencil size={13} />,
              disabled: !writable,
              onClick: () => setViewDesigner({ view: viewMenu.view }),
            },
            {
              label: "删除视图",
              icon: <Trash2 size={13} />,
              danger: true,
              disabled: !writable,
              onClick: () => void confirmDropView(viewMenu.view),
            },
          ]}
        />
      )}

      {createOpen && (
        <CreateTableModal
          connId={connId}
          onClose={() => setCreateOpen(false)}
          onCreated={(name) => {
            setCreateOpen(false);
            void refreshSchema(connId);
            openStructure(connId, name);
          }}
        />
      )}
      {createIndexFor && (
        <CreateIndexModal
          connId={connId}
          table={createIndexFor}
          onClose={() => setCreateIndexFor(null)}
          onCreated={() => {
            setCreateIndexFor(null);
            void refreshSchema(connId);
          }}
        />
      )}
      {ddlView && (
        <DdlModal
          title={ddlView.title}
          sql={ddlView.sql}
          meta={ddlView.meta}
          deleteLabel={ddlView.deleteLabel}
          onDelete={ddlView.onDelete}
          onClose={() => setDdlView(null)}
        />
      )}

      {viewDesigner && (
        <ViewDesignerModal
          connId={connId}
          view={viewDesigner.view}
          onClose={() => setViewDesigner(null)}
          onApplied={(name, oldName) => {
            setViewDesigner(null);
            // 视图重命名后同步相关 Tab（与表重命名同一套联动）
            if (oldName && name !== oldName) renameTableTabs(connId, oldName, name);
          }}
        />
      )}

      {dropViewConfirm && (
        <Modal
          title={`删除视图 · ${dropViewConfirm.view}`}
          onClose={() => setDropViewConfirm(null)}
          width={520}
          footer={
            <>
              <button className="btn" onClick={() => setDropViewConfirm(null)} disabled={dropViewBusy}>
                取消
              </button>
              <button
                className="btn danger"
                onClick={() => void doDropView()}
                disabled={dropViewBusy}
              >
                {dropViewBusy ? "删除中…" : "删除"}
              </button>
            </>
          }
        >
          <p>确定删除视图 <span className="mono">{dropViewConfirm.view}</span> 吗？</p>
          {(dropViewConfirm.preview.warnings ?? []).length > 0 && (
            <ul className="op-warnings">
              {(dropViewConfirm.preview.warnings ?? []).map((w, i) => (
                <li key={i}>{w}</li>
              ))}
            </ul>
          )}
          <pre className="ddl sql-preview">{(dropViewConfirm.preview.sql ?? []).join(";\n")}</pre>
        </Modal>
      )}
      {transferTable && (
        <TransferWizard
          connId={connId}
          sourceTable={transferTable}
          onClose={() => setTransferTable(null)}
        />
      )}
      {flow.element}
    </aside>
  );
}

/** 树分区（表/视图/索引/触发器）。必须定义在模块级：写在组件体内会让
 *  React 每次渲染都视为新组件类型，整棵子树 unmount/remount。 */
function Section({
  title,
  count,
  action,
  open,
  onToggle,
  children,
}: {
  title: string;
  count: number;
  action?: ReactNode;
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}) {
  return (
    <div className="tree-section">
      <div className="tree-section-row">
        <button className="tree-section-header" onClick={onToggle}>
          {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
          <span className="tree-section-title">{title}</span>
          <span className="tree-count">{count}</span>
        </button>
        {action}
      </div>
      {open && <div className="tree-children">{children}</div>}
    </div>
  );
}
