import { useEffect, useState } from "react";
import { Database, Plus, X } from "lucide-react";
import { useConnectionsStore } from "../stores/connectionsStore";
import { useUiStore } from "../stores/uiStore";
import { OpenDatabaseModal } from "./OpenDatabaseModal";
import { ConfirmDialog } from "./Modal";

/** 数据库连接 Tab 条（V2.1 多库并存）。"+" 先弹最近列表（V3.0 UX 改进）。 */
export function ConnectionTabs() {
  const conns = useConnectionsStore((s) => s.conns);
  const activeId = useConnectionsStore((s) => s.activeId);
  const opening = useConnectionsStore((s) => s.opening);
  const activate = useConnectionsStore((s) => s.activate);
  const requestClose = useConnectionsStore((s) => s.requestClose);

  const [openDialog, setOpenDialog] = useState(false);

  return (
    <div className="conn-tabs" role="tablist">
      {conns.map((c) => (
        <div
          key={c.id}
          role="tab"
          aria-selected={c.id === activeId}
          tabIndex={0}
          className={`conn-tab ${c.id === activeId ? "active" : ""}`}
          onClick={() => activate(c.id)}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              activate(c.id);
            }
          }}
          title={c.info.path}
        >
          <Database size={12} className="conn-tab-icon" />
          <span className="conn-tab-name">{c.info.fileName}</span>
          {c.info.readOnly && <span className="conn-tab-ro">只读</span>}
          {/* SQL 页的 BEGIN 还没结束：在哪个页签下都看得见，不然不知道自己的修改还没落盘 */}
          {c.inTransaction && (
            <span
              className="conn-tab-tx"
              title="有未提交的事务（SQL 页执行的 BEGIN 还没有提交或回滚）：这期间的修改随时可能被回滚"
            >
              事务
            </span>
          )}
          <button
            className="conn-tab-close"
            onClick={(e) => {
              e.stopPropagation();
              requestClose(c.id);
            }}
            aria-label={`关闭 ${c.info.fileName}`}
          >
            <X size={11} />
          </button>
        </div>
      ))}
      <button
        className="conn-tab-add"
        disabled={opening}
        onClick={() => setOpenDialog(true)}
        title="打开另一个数据库"
      >
        <Plus size={12} />
      </button>

      {openDialog && <OpenDatabaseModal onClose={() => setOpenDialog(false)} />}
    </div>
  );
}

/** 关闭有未提交事务的连接前确认：关闭连接会回滚事务里的全部修改（含事务期间在表格里做的编辑）。 */
export function CloseConnectionConfirm() {
  const pendingClose = useUiStore((s) => s.pendingClose);
  const setPendingClose = useUiStore((s) => s.setPendingClose);
  const conns = useConnectionsStore((s) => s.conns);
  const conn = pendingClose ? conns.find((c) => c.id === pendingClose) : undefined;

  // 要关的连接已经不在了（被别的路径关掉）：确认框没有对象，收掉
  useEffect(() => {
    if (pendingClose && !conn) setPendingClose(null);
  }, [pendingClose, conn, setPendingClose]);

  if (!pendingClose || !conn) return null;

  return (
    <ConfirmDialog
      title="关闭数据库"
      message={`${conn.info.fileName} 有未提交的事务（SQL 页执行的 BEGIN 还没有提交或回滚）。\n关闭连接会回滚这个事务里的全部修改，包括事务期间在表格里做的编辑。`}
      confirmText="回滚并关闭"
      onConfirm={() => {
        setPendingClose(null);
        void useConnectionsStore.getState().close(conn.id);
      }}
      onCancel={() => setPendingClose(null)}
    />
  );
}
