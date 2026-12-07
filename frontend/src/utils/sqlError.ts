import { getErrorMessage } from "../api/errors";

/**
 * 把 SQLite 驱动的英文报错翻成中文说明（体验优化 9）。
 *
 * 界面收到的错误是「服务层的中文前缀 + 驱动消息」，驱动消息由 modernc.org/sqlite 拼成：
 *   [分类前缀: ] SQLite 的英文消息 [ (扩展结果码)[ (SQLITE_XXX)]]
 * 分类前缀只有 "SQL logic error" / "constraint failed" 两种且可缺省（锁、只读、类型不匹配
 * 这几类没有），错误码后缀同样可缺省。这里不改动原消息：返回「给人看的说明」与
 * 「驱动原始消息」两段——定位回编辑器用的是原文（utils/sqlLocate 按英文消息里的词回找），
 * 排查问题时要搜的也是原文。
 *
 * 规则里的消息格式都是探针从驱动实测的，不是照文档抄的。
 */
export interface ExplainedError {
  /** 说明：识别出时是中文解释（保留服务层的中文前缀），否则就是原消息 */
  summary: string;
  /** 识别出的驱动原始消息（含分类前缀与错误码）；不是驱动消息时为 null */
  detail: string | null;
}

/** 驱动加在消息前的分类名（sqlite3_errstr）。 */
const CLASS_PREFIXES = new Set(["SQL logic error", "constraint failed"]);

/** 结尾的错误码后缀：「 (1)」或「 (5) (SQLITE_BUSY)」。 */
const CODE_SUFFIX = / \(\d+\)(?: \(SQLITE_[A-Z_]+\))?$/;

type Rule = [RegExp, (m: RegExpExecArray) => string];

const OBJECT_KIND: Record<string, string> = {
  table: "表",
  index: "索引",
  trigger: "触发器",
  view: "视图",
};

const RULES: Rule[] = [
  [
    /^near "([^"]*)": syntax error$/,
    (m) =>
      m[1]
        ? `SQL 语法错误：出问题的地方在「${m[1]}」附近`
        : "SQL 语法错误：语句不完整或结尾处有多余的内容",
  ],
  [/^incomplete input$/, () => "SQL 语句不完整：可能少了结尾的关键字、括号或引号"],
  [
    /^unrecognized token: "(.*)"$/,
    (m) =>
      `无法识别的符号「${m[1]}」` +
      (m[1].startsWith("'") || m[1].startsWith('"') ? "（多半是引号没有成对闭合）" : ""),
  ],
  [/^no such column: (.+)$/, (m) => `列不存在：「${m[1]}」`],
  [/^no such table: (.+)$/, (m) => `表不存在：「${m[1]}」`],
  [/^no such index: (.+)$/, (m) => `索引不存在：「${m[1]}」`],
  [/^no such trigger: (.+)$/, (m) => `触发器不存在：「${m[1]}」`],
  [/^no such view: (.+)$/, (m) => `视图不存在：「${m[1]}」`],
  [/^no such window: (.+)$/, (m) => `窗口不存在：「${m[1]}」（要先在 WINDOW 子句里定义）`],
  [/^no such collation sequence: (.+)$/, (m) => `排序规则不存在：「${m[1]}」`],
  [
    /^no such function: (.+)$/,
    (m) => `函数不存在：「${m[1]}」（SQLite 没有这个函数，或名字拼写不对）`,
  ],
  [
    /^no such module: (.+)$/,
    (m) => `虚拟表模块不存在：「${m[1]}」（当前 SQLite 没有编译这个扩展）`,
  ],
  [/^no such savepoint: (.+)$/, (m) => `保存点不存在：「${m[1]}」`],
  [/^table (.+) has no column named (.+)$/, (m) => `表「${m[1]}」没有叫「${m[2]}」的列`],
  [/^table (.+) has (\d+) columns but (\d+) values were supplied$/, (m) => `表「${m[1]}」有 ${m[2]} 列，但提供了 ${m[3]} 个值`],
  [/^(\d+) values for (\d+) columns$/, (m) => `值的个数与列数不一致：给了 ${m[1]} 个值，但只列出了 ${m[2]} 列`],
  [/^(table|index|trigger|view) (.+) already exists$/, (m) => `${OBJECT_KIND[m[1]]}已存在：「${m[2]}」`],
  [/^there is already another table or index with this name: (.+)$/, (m) => `已有同名的表或索引：「${m[1]}」`],
  [
    /^ambiguous column name: (.+)$/,
    (m) => `列名不明确：「${m[1]}」（多张表里都有这一列，请写成「表名.列名」）`,
  ],
  [/^UNIQUE constraint failed: (.+)$/, (m) => `唯一约束冲突：「${m[1]}」的值已经存在`],
  [/^PRIMARY KEY must be unique$/, () => "主键冲突：主键值已经存在"],
  [/^NOT NULL constraint failed: (.+)$/, (m) => `非空约束冲突：「${m[1]}」不能为空（NULL）`],
  [/^CHECK constraint failed: (.+)$/, (m) => `检查约束冲突：${m[1]}（写入的值不满足 CHECK 条件）`],
  [
    /^FOREIGN KEY constraint failed$/,
    () => "外键约束冲突：被引用的记录不存在，或被引用的记录仍然被其他行引用",
  ],
  [
    /^datatype mismatch$/,
    () => "数据类型不匹配：常见于给 INTEGER PRIMARY KEY 列写入了无法转成整数的文本",
  ],
  [
    /^database(?: table)? is locked(?!: .+)$/,
    () =>
      "数据库被锁定：其他程序或连接正在占用它，等满超时时间仍拿不到锁；请等对方提交事务或关闭文件后重试",
  ],
  [/^attempt to write a readonly database$/, () => "数据库以只读方式打开（或文件不可写），不能写入"],
  [
    /^cannot (commit|rollback) - no transaction is active$/,
    (m) => `当前没有打开的事务，无法${m[1] === "commit" ? "提交" : "回滚"}`,
  ],
  [/^cannot start a transaction within a transaction$/, () => "已经在事务里，不能再开启新事务（先提交或回滚当前事务）"],
  [/^cannot VACUUM from within a transaction$/, () => "VACUUM 不能在事务里执行（先提交或回滚当前事务）"],
  [/^cannot VACUUM - SQL statements in progress$/, () => "还有查询没结束，暂时不能 VACUUM（稍后重试）"],
  [/^wrong number of arguments to function (.+)$/, (m) => `函数 ${m[1]} 的参数个数不对`],
  [
    /^misuse of aggregate (?:function )?(.+)$/,
    (m) =>
      `聚合函数 ${m[1]} 用错了位置（只能用在 SELECT 列表、HAVING、ORDER BY 里，不能用在 WHERE 或 GROUP BY 里）`,
  ],
  [/^aggregate functions are not allowed in the GROUP BY clause$/, () => "GROUP BY 里不能使用聚合函数"],
  [/^HAVING clause on a non-aggregate query$/, () => "HAVING 只能用在带 GROUP BY 或聚合函数的查询里"],
  [/^AUTOINCREMENT is only allowed on an INTEGER PRIMARY KEY$/, () => "AUTOINCREMENT 只能用在类型严格为 INTEGER 的主键列上"],
  [
    /^Cannot add a (PRIMARY KEY|UNIQUE) column$/,
    (m) => `ALTER TABLE ADD COLUMN 不能加${m[1] === "PRIMARY KEY" ? "主键" : " UNIQUE"}列（请在「重新设计表」里调整）`,
  ],
  [
    /^object name reserved for internal use: (.+)$/,
    (m) => `名字「${m[1]}」用了 SQLite 的保留前缀（sqlite_ 开头），不能用作对象名`,
  ],
  [/^generated column loop on "(.+)"$/, (m) => `生成列「${m[1]}」的表达式引用了它自己（循环引用）`],
  [/^generated columns cannot be part of the PRIMARY KEY$/, () => "生成列不能作为主键的一部分"],
  [
    /^\d+(?:st|nd|rd|th) ORDER BY term out of range - should be between 1 and (\d+)$/,
    (m) => `ORDER BY 的序号超出范围（应在 1 到 ${m[1]} 之间）`,
  ],
  [/^sub-select returns (\d+) columns - expected (\d+)$/, (m) => `子查询返回了 ${m[1]} 列，但这里需要 ${m[2]} 列`],
  [/^row value misused$/, () => "行值（括号里列出的多个值）不能这样使用"],
  [/^malformed JSON$/, () => "JSON 文本格式不正确"],
  [/^view (.+) may not be altered$/, (m) => `视图「${m[1]}」不能改名（请删除后重建）`],
  [/^cannot modify (.+) because it is a view$/, (m) => `视图「${m[1]}」不能直接修改（只能通过 INSTEAD OF 触发器）`],
  [/^default value of column \[(.+)\] is not constant$/, (m) => `列「${m[1]}」的默认值必须是常量`],
  [/^unsafe use of (.+)$/, (m) => `函数 ${m[1]} 不能在这里使用（它只允许出现在最外层的查询里）`],
  [/^too many levels of trigger recursion$/, () => "触发器递归层数过多（触发器之间互相触发了）"],
  [/^unable to identify the object to be reindexed$/, () => "REINDEX 找不到指定的对象"],
  [/^not authorized$/, () => "SQLite 拒绝了这个操作（未授权，例如加载扩展）"],
  [
    /^missing argument with index (\d+)$/,
    () => "语句里有参数占位符（?），但本页不提供参数值：请把值直接写进语句",
  ],
  [/^missing named argument "(.+)"$/, (m) => `语句里有命名参数「:${m[1]}」，但本页不提供参数值：请把值直接写进语句`],
  [/^interrupted$/, () => "操作被中断"],
  [/^out of memory$/, () => "内存不足"],
  [/^database or disk is full$/, () => "数据库文件所在的磁盘已满"],
  [/^disk I\/O error.*$/, () => "磁盘读写错误：文件可能被其他程序占用、被移走，或存储介质有问题"],
  [
    /^unable to open database file.*$/,
    () => "无法打开数据库文件：文件不存在、没有访问权限，或只读打开 WAL 库时无法创建共享内存文件",
  ],
  [/^file is not a database$/, () => "这个文件不是 SQLite 数据库（或已损坏、被加密）"],
  [/^database disk image is malformed$/, () => "数据库文件已损坏"],
  [/^string or blob too big$/, () => "文本或 BLOB 超过了 SQLite 的大小上限（默认 10 亿字节）"],
];

/** 一条驱动消息的中文说明；不认识时返回 null。 */
function translate(text: string): string | null {
  // error in view/trigger X: … 的内层还是一条驱动消息，递归翻
  const inner = /^error in (view|trigger) (.+?): (.+)$/.exec(text);
  if (inner) {
    const rest = translate(inner[3]);
    if (rest !== null) {
      return `${inner[1] === "view" ? "视图" : "触发器"}「${inner[2]}」的定义有问题：${rest}`;
    }
  }
  for (const [re, render] of RULES) {
    const m = re.exec(text);
    if (m) return render(m);
  }
  return null;
}

export function explainError(message: string): ExplainedError {
  const suffix = CODE_SUFFIX.exec(message)?.[0] ?? "";
  const body = suffix ? message.slice(0, -suffix.length) : message;
  const parts = body.split(": ");
  const join = (from: number, to = parts.length) => parts.slice(from, to).join(": ");

  // 带分类前缀：整个消息一定是驱动的。不认识的也把前缀与错误码从说明里去掉
  // （分类前缀不能是最后一段，否则那是个叫 "constraint failed" 的表名之类）
  const cls = parts.findIndex((p, i) => i < parts.length - 1 && CLASS_PREFIXES.has(p));
  if (cls >= 0) {
    const text = join(cls + 1);
    const prefix = join(0, cls);
    return {
      summary: (prefix ? `${prefix}: ` : "") + (translate(text) ?? text),
      detail: `${parts[cls]}: ${text}${suffix}`,
    };
  }
  // 没有分类前缀：从最长的候选开始按规则找（先命中更长的，名字里恰好含冒号的才不会被截断）
  for (let i = 0; i < parts.length; i++) {
    const candidate = join(i);
    const zh = translate(candidate);
    if (zh !== null) {
      const prefix = join(0, i);
      return { summary: (prefix ? `${prefix}: ` : "") + zh, detail: candidate + suffix };
    }
  }
  return { summary: message, detail: null };
}

/** 对任意 thrown 值做说明（先按 api/errors 取出消息文本）。 */
export function describeError(error: unknown): ExplainedError {
  return explainError(getErrorMessage(error));
}
