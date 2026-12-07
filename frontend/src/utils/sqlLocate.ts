/**
 * 把 SQLite 的报错位置映射回 SQL 文本。SQLite 不给偏移，只有消息里的一个词
 * （near "X"、no such column: X 之类），所以是按词回找：跳过注释与字符串字面量、
 * 按整词匹配；找不到时不定位，只展示错误消息。
 */
export interface SqlRange {
  start: number;
  end: number;
}

const isIdentChar = (ch: string | undefined): boolean =>
  ch !== undefined && /[A-Za-z0-9_$\u0080-\uffff]/.test(ch);

/** 去掉标识符外层的引号（"x"、`x`、[x]）。 */
function unquote(token: string): string {
  const inner = token.replace(/^\[/, '"').replace(/\]$/, '"');
  return inner.length >= 2 && (inner[0] === '"' || inner[0] === "'" || inner[0] === "`") &&
    inner[inner.length - 1] === inner[0]
    ? inner.slice(1, -1)
    : token;
}

/** 从错误消息里取出可以回编辑器定位的词；没有则返回 null。
 *  消息的两头都有外壳：服务层的前缀（"执行 SQL 失败: "）与驱动的分类前缀
 *  （"SQL logic error: "）在前面，错误码后缀 " (1)" 在结尾，可定位的词夹在中间，
 *  所以在消息里找而不是只看开头。 */
export function errorToken(message: string): string | null {
  const text = message.trim().replace(/\s*\(\d+\)\s*$/, "");
  const patterns: RegExp[] = [
    /\bnear "([^"]*)"/,
    /\bunrecognized token: "([^"]*)"/,
    /\b(?:no such (?:column|table|function|index|trigger|view)|ambiguous column name):\s*(.+)$/,
    /\btable .+ has no column named (.+)$/,
  ];
  for (const re of patterns) {
    const m = re.exec(text);
    if (m) {
      const token = unquote(m[1].trim());
      return token || null;
    }
  }
  return null;
}

/** 结束引号之后的下标；引号未闭合时返回文本长度。 */
function skipQuoted(sql: string, i: number): number {
  const closing = sql[i] === "[" ? "]" : sql[i];
  const usesEscape = closing === "'" || closing === '"' || closing === "`";
  for (let j = i + 1; j < sql.length; j++) {
    if (sql[j] !== closing) continue;
    if (usesEscape && sql[j + 1] === closing) {
      j++;
      continue;
    }
    return j + 1;
  }
  return sql.length;
}

/** 在注释与字符串字面量之外按整词查找；引号标识符的内容等于该词时定位到引号里面。 */
function scanFor(sql: string, token: string): SqlRange | null {
  let i = 0;
  while (i < sql.length) {
    const ch = sql[i];
    if (ch === "'" || ch === '"' || ch === "`" || ch === "[") {
      const end = skipQuoted(sql, i);
      if (ch !== "'" && sql.slice(i + 1, end - 1) === token) return { start: i + 1, end: end - 1 };
      i = end;
    } else if (ch === "-" && sql[i + 1] === "-") {
      const nl = sql.indexOf("\n", i);
      i = nl < 0 ? sql.length : nl + 1;
    } else if (ch === "/" && sql[i + 1] === "*") {
      const close = sql.indexOf("*/", i + 2);
      i = close < 0 ? sql.length : close + 2;
    } else {
      if (sql.startsWith(token, i) && !isIdentChar(sql[i - 1]) && !isIdentChar(sql[i + token.length])) {
        return { start: i, end: i + token.length };
      }
      i++;
    }
  }
  return null;
}

/** 在 SQL 文本里定位一个词。带表限定名的词（u.name）找不到时退回列名本身；
 * 都找不到时按原样子串兜底（词可能带着引号出现在文本里）。 */
export function locateSqlToken(sql: string, token: string): SqlRange | null {
  if (!token) return null;
  const candidates = [token];
  const dot = token.lastIndexOf(".");
  if (dot >= 0 && dot < token.length - 1) candidates.push(token.slice(dot + 1));
  for (const cand of candidates) {
    const at = scanFor(sql, cand);
    if (at) return at;
  }
  const idx = sql.indexOf(token);
  return idx >= 0 ? { start: idx, end: idx + token.length } : null;
}

/** 出错的词在语句文本里的位置；消息里没有可定位的词时返回 null。 */
export function locateError(sql: string, message: string): SqlRange | null {
  const token = errorToken(message);
  return token ? locateSqlToken(sql, token) : null;
}
