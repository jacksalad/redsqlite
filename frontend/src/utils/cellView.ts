/** 单元格查看器的纯逻辑（体验优化 7）：Base64 解码、文本识别、十六进制 dump、JSON 美化、另存为的扩展名推断。
 *  后端把完整内容按字节 Base64 传来（与库里的字节一致），这里的解码结果就是那些字节。 */

/** JSON 美化的上限：再大的文本 JSON.parse 会卡住界面。 */
export const JSON_PRETTY_LIMIT = 4 * 1024 * 1024;

export function decodeBase64(b64: string): Uint8Array {
  if (!b64) return new Uint8Array(0);
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function bytesToText(bytes: Uint8Array): string {
  return new TextDecoder("utf-8").decode(bytes);
}

const TEXT_SNIFF_BYTES = 8192;

/** 去掉抽样末尾可能被截断的多字节序列（最多 3 个字节），避免把"截断"误判成非法 UTF-8。 */
function trimIncompleteUtf8(sample: Uint8Array): Uint8Array {
  let end = sample.length;
  while (end > 0 && (sample[end - 1] & 0xc0) === 0x80) end--;
  if (end > 0 && (sample[end - 1] & 0x80) !== 0) end--;
  return sample.subarray(0, end);
}

/** 字节是否像文本：抽样里没有 NUL，且是合法 UTF-8。BLOB 里存的常常是 JSON、XML、日志。 */
export function looksLikeText(bytes: Uint8Array): boolean {
  const whole = bytes.subarray(0, TEXT_SNIFF_BYTES);
  for (let i = 0; i < whole.length; i++) {
    if (whole[i] === 0) return false;
  }
  const sample = whole.length < bytes.length ? trimIncompleteUtf8(whole) : whole;
  try {
    new TextDecoder("utf-8", { fatal: true }).decode(sample);
    return true;
  } catch {
    return false;
  }
}

export interface HexLine {
  offset: string;
  hex: string;
  ascii: string;
}

/** 十六进制的总行数（16 字节一行）。 */
export function hexLineCount(bytes: Uint8Array): number {
  return Math.ceil(bytes.length / 16);
}

/** 从 fromLine 行起生成最多 lineCount 行（偏移、十六进制、可打印字符），调用方按窗口取行数。 */
export function hexDump(bytes: Uint8Array, fromLine: number, lineCount: number): HexLine[] {
  const lines: HexLine[] = [];
  const end = Math.min(hexLineCount(bytes), fromLine + lineCount);
  for (let line = fromLine; line < end; line++) {
    const start = line * 16;
    const cells: string[] = [];
    let ascii = "";
    for (let i = 0; i < 16; i++) {
      const b = start + i < bytes.length ? bytes[start + i] : undefined;
      if (b === undefined) {
        cells.push("  ");
        continue;
      }
      cells.push(b.toString(16).padStart(2, "0"));
      ascii += b >= 0x20 && b < 0x7f ? String.fromCharCode(b) : "·";
    }
    lines.push({
      offset: start.toString(16).padStart(8, "0"),
      hex: `${cells.slice(0, 8).join(" ")}  ${cells.slice(8).join(" ")}`,
      ascii,
    });
  }
  return lines;
}

export type JsonCheck = { kind: "none" } | { kind: "pretty"; text: string } | { kind: "too-large" };

/** 文本是 JSON 就给出美化后的版本；不是 JSON 返回 none，超过上限返回 too-large（由界面说明原因）。 */
export function checkJson(text: string): JsonCheck {
  const head = text.slice(0, 64).trimStart();
  if (head[0] !== "{" && head[0] !== "[") return { kind: "none" };
  if (text.length > JSON_PRETTY_LIMIT) return { kind: "too-large" };
  try {
    return { kind: "pretty", text: JSON.stringify(JSON.parse(text), null, 2) };
  } catch {
    return { kind: "none" };
  }
}

/** 另存为时按内容推断扩展名（只看开头，内容多大都不影响速度）。 */
export function textExtension(text: string): string {
  const head = text.slice(0, 4096);
  const trimmed = head.trimStart();
  if (!trimmed) return "txt";
  const first = trimmed[0];
  if (first === "{" || first === "[") {
    if (checkJson(text).kind !== "none") return "json";
  }
  const lower = trimmed.toLowerCase();
  if (lower.startsWith("<?xml")) return "xml";
  if (lower.startsWith("<!doctype html") || lower.includes("<html")) return "html";
  if (/^#{1,6}\s+\S/m.test(trimmed) || /^```\S*/m.test(trimmed)) return "md";
  // CSV：前两行的逗号个数一致且不少于 2
  const [line1, line2] = head.split(/\r?\n/, 2);
  const count = (s: string | undefined, ch: string) => (s ? s.split(ch).length - 1 : 0);
  for (const sep of [",", ";", "\t"]) {
    const n = count(line1, sep);
    if (n >= 2 && count(line2, sep) === n) return "csv";
  }
  return "txt";
}
