import { useEffect, useState } from "react";
import { Database } from "lucide-react";
import { Toolbar } from "./components/Toolbar";
import { SchemaTree } from "./components/SchemaTree";
import { TabPanes } from "./components/TabPanes";
import { TabsBar } from "./components/TabsBar";
import { ConnectionTabs, CloseConnectionConfirm } from "./components/ConnectionTabs";
import { ToastHost } from "./components/ToastHost";
import { TaskIndicator } from "./components/TaskIndicator";
import { SettingsModal } from "./components/SettingsModal";
import { ImportWizard } from "./components/ImportWizard";
import { WelcomePage } from "./pages/WelcomePage";
import { TableDataPage } from "./pages/TableDataPage";
import { StructurePage } from "./pages/StructurePage";
import { QueryPage } from "./pages/QueryPage";
import * as api from "./api";
import { useConnectionsStore } from "./stores/connectionsStore";
import { useSettingsStore } from "./stores/settingsStore";
import { useTabsStore } from "./stores/tabsStore";
import { useUiStore } from "./stores/uiStore";
import { applyTheme } from "./utils/theme";
import { visibleTabId } from "./utils/tabFocus";
import { watchTasks } from "./utils/taskEvents";
import { watchOpenFiles } from "./utils/openFiles";
import { buildSession, restoreSession } from "./utils/session";

/** 工作现场的自动保存间隔（体验优化 10）：状态变化后等输入停顿再写，避免每敲一个字落一次盘。 */
const SESSION_SAVE_DELAY_MS = 800;

/** 内容区：所有 Tab 常驻挂载、只显示激活的那个（切换不丢状态，见 TabPanes）。 */
function TabPages() {
  const tabs = useTabsStore((s) => s.tabs);
  const activeId = useTabsStore((s) => s.activeId);
  const activeConnId = useConnectionsStore((s) => s.activeId);
  // 只显示当前激活连接的 Tab（不变量 9）：连接与 Tab 的激活分属两个 store，
  // 两步之间的中间态里宁可显示空状态，也不能把另一个库的页面顶出来
  return (
    <TabPanes
      items={tabs}
      activeId={visibleTabId(tabs, activeId, activeConnId)}
      render={(tab, active) => {
        if (tab.kind === "table") return <TableDataPage tab={tab} active={active} />;
        if (tab.kind === "structure") return <StructurePage tab={tab} active={active} />;
        return <QueryPage tab={tab} active={active} />;
      }}
    />
  );
}

export default function App() {
  const conns = useConnectionsStore((s) => s.conns);
  const activeId = useConnectionsStore((s) => s.activeId);
  const loadSettings = useSettingsStore((s) => s.load);
  const loadRecent = useConnectionsStore((s) => s.loadRecent);
  const newSqlTab = useTabsStore((s) => s.newSqlTab);
  const importOpen = useUiStore((s) => s.importOpen);
  const setImportOpen = useUiStore((s) => s.setImportOpen);

  const hasActive = conns.length > 0 && !!activeId;
  const theme = useSettingsStore((s) => s.settings.theme);
  // 有 .db 文件被拖到窗口上：显示"松开以打开"的遮罩（体验优化 6）
  const [fileDrag, setFileDrag] = useState(false);
  // 工作现场恢复完才开始保存：否则启动瞬间的"什么都没打开"会把上次的现场覆盖掉
  const [sessionReady, setSessionReady] = useState(false);
  const tabs = useTabsStore((s) => s.tabs);
  const activeTabId = useTabsStore((s) => s.activeId);

  useEffect(() => {
    void loadRecent();
    void (async () => {
      try {
        // 设置先加载完再恢复现场：恢复与否是设置项
        await loadSettings();
        // 启动：先恢复上次的工作现场，再打开启动参数 / 第二个实例 / 拖放进来的文件
        await watchOpenFiles(restoreSession);
      } finally {
        setSessionReady(true);
      }
    })();
    // 长任务清单（导出/导入/重建/传输/统计/查询）经事件推送，整个应用订阅一次
    watchTasks();
  }, [loadSettings, loadRecent]);

  // 工作现场自动保存（体验优化 10）：打开的库、激活连接、SQL 页签草稿
  useEffect(() => {
    if (!sessionReady) return;
    const handle = window.setTimeout(() => {
      // 保存失败后端只记日志：现场不是关键数据，不值得弹错误
      void api.saveSession(buildSession({ conns, activeConnId: activeId, tabs, activeTabId })).catch(
        () => {},
      );
    }, SESSION_SAVE_DELAY_MS);
    return () => window.clearTimeout(handle);
  }, [sessionReady, conns, activeId, tabs, activeTabId]);

  // 主题：立即应用；跟随系统时监听系统切换
  useEffect(() => {
    applyTheme(theme);
    if (theme !== "system") return;
    const media = window.matchMedia("(prefers-color-scheme: light)");
    const onChange = () => applyTheme("system");
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, [theme]);

  // Ctrl+T 在当前连接下新建查询 Tab
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.ctrlKey && (e.key === "t" || e.key === "T")) {
        e.preventDefault();
        const conn = useConnectionsStore.getState().activeId;
        if (conn) newSqlTab(conn);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [newSqlTab]);

  // 拖放遮罩的显示与收起。文件路径不在这里取：Wails 运行时按指针下的元素找
  // data-file-drop-target（根节点上带着），把路径送回 Go，再经 OPEN_FILES_EVENT 回到前端。
  // 遮罩本身 pointer-events: none，不会改变指针下的元素。
  useEffect(() => {
    // 计数而不是单纯的进入/离开：拖过子元素时 dragenter / dragleave 成对触发，归零才是真的离开窗口
    let depth = 0;
    const isFileDrag = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes("Files");
    const onEnter = (e: DragEvent) => {
      if (!isFileDrag(e)) return;
      depth += 1;
      setFileDrag(true);
    };
    const onOver = (e: DragEvent) => {
      // 兜底：多收了一次 dragleave 时，下一次鼠标移动把遮罩找回来
      if (depth > 0 || !isFileDrag(e)) return;
      depth = 1;
      setFileDrag(true);
    };
    const onLeave = () => {
      if (depth === 0) return;
      depth -= 1;
      if (depth === 0) setFileDrag(false);
    };
    const onDrop = () => {
      depth = 0;
      setFileDrag(false);
    };
    window.addEventListener("dragenter", onEnter);
    window.addEventListener("dragover", onOver);
    window.addEventListener("dragleave", onLeave);
    window.addEventListener("drop", onDrop);
    return () => {
      window.removeEventListener("dragenter", onEnter);
      window.removeEventListener("dragover", onOver);
      window.removeEventListener("dragleave", onLeave);
      window.removeEventListener("drop", onDrop);
    };
  }, []);

  return (
    <div className="app-root" data-file-drop-target="">
      <Toolbar />
      {conns.length > 0 && <ConnectionTabs />}
      <div className="app-body">
        {hasActive ? (
          <>
            <SchemaTree />
            <main className="content">
              <TabsBar />
              <TabPages />
            </main>
          </>
        ) : (
          <main className="content">
            <WelcomePage />
          </main>
        )}
      </div>
      <ToastHost />
      <CloseConnectionConfirm />
      <TaskIndicator />
      <SettingsModal />
      {importOpen && activeId && (
        <ImportWizard connId={activeId} onClose={() => setImportOpen(false)} />
      )}
      {fileDrag && (
        <div className="drop-overlay" aria-hidden="true">
          <div className="drop-overlay-card">
            <Database size={30} strokeWidth={1.5} />
            <span>松开以打开数据库</span>
            <span className="muted small">支持 .db / .sqlite / .sqlite3 / .db3</span>
          </div>
        </div>
      )}
    </div>
  );
}
