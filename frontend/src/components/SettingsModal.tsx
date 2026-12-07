import { useEffect, useState } from "react";
import { Modal } from "./Modal";
import { useSettingsStore } from "../stores/settingsStore";
import { useUiStore } from "../stores/uiStore";
import { toastSuccess } from "../stores/toastStore";
import { settleNumberInput } from "../utils/settingsInput";
import type { Settings } from "../types";

/** 设置弹窗（文档 6.1：WAL 为可选；13.3：默认限制）。 */
export function SettingsModal() {
  const open = useUiStore((s) => s.settingsOpen);
  const setOpen = useUiStore((s) => s.setSettingsOpen);
  const settings = useSettingsStore((s) => s.settings);
  const save = useSettingsStore((s) => s.save);

  const [draft, setDraft] = useState<Settings>(settings);

  useEffect(() => {
    if (open) setDraft(settings);
  }, [open, settings]);

  if (!open) return null;

  const submit = async () => {
    const saved = await save(draft);
    if (saved) {
      toastSuccess("设置已保存");
      if (draft.enableWAL !== settings.enableWAL) {
        toastSuccess("WAL 设置将在下次打开数据库时生效");
      }
      setOpen(false);
    }
  };

  return (
    <Modal
      title="设置"
      onClose={() => setOpen(false)}
      width={460}
      footer={
        <>
          <button className="btn" onClick={() => setOpen(false)}>
            取消
          </button>
          <button className="btn primary" onClick={() => void submit()}>
            保存
          </button>
        </>
      }
    >
      <div className="settings-form">
        <label className="settings-row">
          <div>
            <span>表数据每页行数</span>
            <span className="muted small">10 – 1000</span>
          </div>
          <NumberField
            value={draft.pageSize}
            min={10}
            max={1000}
            onCommit={(pageSize) => setDraft((d) => ({ ...d, pageSize }))}
          />
        </label>

        <label className="settings-row">
          <div>
            <span>SQL 执行超时（秒）</span>
            <span className="muted small">1 – 600，超时自动中止</span>
          </div>
          <NumberField
            value={Math.round(draft.queryTimeoutMs / 1000)}
            min={1}
            max={600}
            onCommit={(seconds) => setDraft((d) => ({ ...d, queryTimeoutMs: seconds * 1000 }))}
          />
        </label>

        <label className="settings-row">
          <div>
            <span>单次查询最大返回行数</span>
            <span className="muted small">100 – 1000000，超出部分截断（可导出全部）</span>
          </div>
          <NumberField
            value={draft.maxQueryRows}
            min={100}
            max={1000000}
            step={100}
            onCommit={(maxQueryRows) => setDraft((d) => ({ ...d, maxQueryRows }))}
          />
        </label>

        <label className="settings-row">
          <div>
            <span>界面主题</span>
            <span className="muted small">跟随系统或固定浅色/深色</span>
          </div>
          <select
            value={draft.theme}
            onChange={(e) => setDraft((d) => ({ ...d, theme: e.target.value }))}
          >
            <option value="system">跟随系统</option>
            <option value="light">浅色</option>
            <option value="dark">深色</option>
          </select>
        </label>

        <label className="settings-row">
          <div>
            <span>打开数据库时启用 WAL 模式</span>
            <span className="muted small">
              提升写入并发，但会改变文件行为（生成 -wal/-shm 文件），下次打开生效
            </span>
          </div>
          <input
            type="checkbox"
            checked={draft.enableWAL}
            onChange={(e) => setDraft((d) => ({ ...d, enableWAL: e.target.checked }))}
          />
        </label>

        <label className="settings-row">
          <div>
            <span>导出 CSV 时防范公式注入</span>
            <span className="muted small">
              给以 = + - @ 开头的文本加一个单引号，避免用 Excel 打开时被当作公式执行；纯数字不受影响
            </span>
          </div>
          <input
            type="checkbox"
            checked={!draft.exportRawCSV}
            onChange={(e) => setDraft((d) => ({ ...d, exportRawCSV: !e.target.checked }))}
          />
        </label>

        <label className="settings-row">
          <div>
            <span>启动时恢复上次的工作现场</span>
            <span className="muted small">
              重新打开上次打开的数据库，并找回 SQL 页签里写了一半的语句；以只读方式打开的库仍按只读恢复
            </span>
          </div>
          <input
            type="checkbox"
            checked={!draft.disableSessionRestore}
            onChange={(e) => setDraft((d) => ({ ...d, disableSessionRestore: !e.target.checked }))}
          />
        </label>

        <p className="muted small settings-note">
          设置保存在用户配置目录（%APPDATA%\RedSQLite），修改失败会提示具体原因。
        </p>
      </div>
    </Modal>
  );
}

/** 数字设置项：编辑期间保留原始输入，失焦或回车时才按范围收拢。
 *  逐键 clamp 会把正在输入的 5000 先抬到下限、再一路改成另一个数。 */
function NumberField({
  value,
  min,
  max,
  step,
  onCommit,
}: {
  value: number;
  min: number;
  max: number;
  step?: number;
  onCommit: (next: number) => void;
}) {
  const [text, setText] = useState(String(value));
  // 草稿被重置（重新打开弹窗）时同步显示
  useEffect(() => {
    setText(String(value));
  }, [value]);

  const commit = () => {
    const next = settleNumberInput(text, min, max, value);
    setText(String(next));
    if (next !== value) onCommit(next);
  };

  return (
    <input
      type="number"
      min={min}
      max={max}
      step={step}
      value={text}
      onChange={(e) => setText(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key !== "Enter") return;
        commit();
        e.currentTarget.blur();
      }}
    />
  );
}
