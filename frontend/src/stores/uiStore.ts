import { create } from "zustand";

interface UiState {
  settingsOpen: boolean;
  setSettingsOpen: (open: boolean) => void;
  importOpen: boolean;
  setImportOpen: (open: boolean) => void;
  /** 待确认关闭的连接：它有未提交的事务，关闭会回滚其中的修改（CloseConnectionConfirm）。 */
  pendingClose: string | null;
  setPendingClose: (id: string | null) => void;
}

export const useUiStore = create<UiState>((set) => ({
  settingsOpen: false,
  setSettingsOpen: (open) => set({ settingsOpen: open }),
  importOpen: false,
  setImportOpen: (open) => set({ importOpen: open }),
  pendingClose: null,
  setPendingClose: (id) => set({ pendingClose: id }),
}));
