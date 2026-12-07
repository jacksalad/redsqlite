/**
 * 导入向导的选项与校验（体验优化 3）：CSV 编码/分隔符、"导入到新表"的默认表名与提交前校验。
 * 这里只做界面层的即时反馈，最终校验一律在后端。
 */

/** 编码选项：value 即后端取值，空串 = 自动识别。 */
export const ENCODING_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: "", label: "自动识别" },
  { value: "utf-8", label: "UTF-8" },
  { value: "gbk", label: "GBK（中文 Windows 默认）" },
  { value: "utf-16", label: "UTF-16" },
];

/** 分隔符选项：value 即后端取值，空串 = 自动识别。 */
export const DELIM_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: "", label: "自动识别" },
  { value: ",", label: ", 逗号" },
  { value: ";", label: "; 分号" },
  { value: "\t", label: "Tab 制表符" },
  { value: "|", label: "| 竖线" },
  { value: " ", label: '" " 空格' },
];

/** 下拉里的"其他"项：分隔符取旁边单字符输入框的值。不能用某个真实字符当哨兵。 */
export const CUSTOM_DELIM = "other";

/** 新表列类型选项（SQLite 类型亲和名，后端 schemadsl 校验）。 */
export const COLUMN_TYPE_OPTIONS: ReadonlyArray<string> = ["TEXT", "INTEGER", "REAL", "NUMERIC", "BLOB"];

/** 预览报告的编码名（utf-16le / utf-16be …）转成界面文案；空串表示不涉及（Excel）。 */
export function describeEncoding(code: string): string {
  switch (code) {
    case "":
      return "";
    case "gbk":
      return "GBK";
    case "utf-8":
      return "UTF-8";
    case "utf-16le":
      return "UTF-16（小端）";
    case "utf-16be":
      return "UTF-16（大端）";
    default:
      return code.toUpperCase();
  }
}

/** 预览报告的分隔符转成界面文案（不可见字符不能直接显示）。 */
export function describeDelim(delim: string): string {
  switch (delim) {
    case "\t":
      return "Tab";
    case " ":
      return "空格";
    case "":
      return "";
    default:
      return delim;
  }
}

/**
 * 把分隔符下拉与"其他"输入框合成后端取值。出错时 delim 为空串（先按自动识别预览），
 * error 是给用户看的提示；调用方应据此禁用"下一步"。
 */
export function resolveDelim(choice: string, custom: string): { delim: string; error: string } {
  if (choice !== CUSTOM_DELIM) return { delim: choice, error: "" };
  const chars = Array.from(custom.trim());
  if (chars.length !== 1) return { delim: "", error: "分隔符只能是单个字符" };
  if (chars[0] === '"' || chars[0] === "\r" || chars[0] === "\n") {
    return { delim: "", error: "这个字符与 CSV 语法冲突，不能当分隔符" };
  }
  return { delim: chars[0], error: "" };
}

/**
 * 由文件名给出新表的默认表名：去掉扩展名，白名单以外的字符折成一个 _，首尾因替换产生的 _
 * 去掉。与后端 identifier.Suggest 的规则保持一致——这只是默认值，表名最终由后端校验。
 */
export function baseTableName(path: string): string {
  const file = path.split(/[\\/]/).pop() ?? "";
  const base = file.replace(/\.[^.]+$/, "");
  const outside = "[^\\p{L}\\p{N}_$#.\\- ]+";
  return base
    .replace(new RegExp(`^${outside}|${outside}$`, "gu"), "")
    .replace(new RegExp(outside, "gu"), "_");
}

/** "导入到新表"提交前的本地校验：返回给用户看的提示，空串 = 通过。 */
export function validateNewTable(name: string, columns: ReadonlyArray<{ name: string; type: string }>): string {
  if (!name.trim()) return "请填写新表名";
  if (columns.length === 0) return "没有可导入的列";
  const seen = new Set<string>();
  for (let i = 0; i < columns.length; i++) {
    const col = columns[i];
    if (!col.name.trim()) return `第 ${i + 1} 列的列名不能为空`;
    if (seen.has(col.name.trim())) return `列名重复：${col.name.trim()}`;
    seen.add(col.name.trim());
    if (!col.type.trim()) return `第 ${i + 1} 列（${col.name.trim()}）请选择类型`;
  }
  return "";
}
