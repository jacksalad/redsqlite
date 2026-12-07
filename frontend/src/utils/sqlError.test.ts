import { describe, expect, it } from "vitest";
import { describeError, explainError } from "./sqlError";

// 体验优化 9：SQLite 的英文报错翻成中文。用例里的原始消息都是探针从驱动/服务层实测的格式。
describe("explainError", () => {
  it("识别驱动错误：中文说明 + 保留服务层前缀与原始消息", () => {
    expect(explainError("执行 SQL 失败: SQL logic error: no such column: nope (1)")).toEqual({
      summary: "执行 SQL 失败: 列不存在：「nope」",
      detail: "SQL logic error: no such column: nope (1)",
    });
    expect(explainError("插入数据失败: constraint failed: UNIQUE constraint failed: uq.code (2067)")).toEqual({
      summary: "插入数据失败: 唯一约束冲突：「uq.code」的值已经存在",
      detail: "constraint failed: UNIQUE constraint failed: uq.code (2067)",
    });
  });

  it("批量执行的逐条错误没有服务层前缀", () => {
    expect(explainError("constraint failed: NOT NULL constraint failed: nn.a (1299)")).toEqual({
      summary: "非空约束冲突：「nn.a」不能为空（NULL）",
      detail: "constraint failed: NOT NULL constraint failed: nn.a (1299)",
    });
    expect(explainError("SQL logic error: no such table: nosuch (1)").summary).toBe("表不存在：「nosuch」");
  });

  it("没有分类前缀的消息（锁、只读、类型不匹配）也能识别", () => {
    expect(explainError("执行 SQL 失败: database is locked (5) (SQLITE_BUSY)")).toEqual({
      summary:
        "执行 SQL 失败: 数据库被锁定：其他程序或连接正在占用它，等满超时时间仍拿不到锁；请等对方提交事务或关闭文件后重试",
      detail: "database is locked (5) (SQLITE_BUSY)",
    });
    expect(explainError("执行 SQL 失败: attempt to write a readonly database (8)").summary).toBe(
      "执行 SQL 失败: 数据库以只读方式打开（或文件不可写），不能写入",
    );
    expect(explainError("执行 SQL 失败: datatype mismatch (20)").detail).toBe("datatype mismatch (20)");
    expect(explainError("执行 SQL 失败: string or blob too big (18)").summary).toContain("大小上限");
  });

  it("约束冲突的几种写法", () => {
    const s = (m: string) => explainError(m).summary;
    expect(s("constraint failed: CHECK constraint failed: a > 0 (275)")).toBe(
      "检查约束冲突：a > 0（写入的值不满足 CHECK 条件）",
    );
    expect(s("constraint failed: CHECK constraint failed: positive (275)")).toBe(
      "检查约束冲突：positive（写入的值不满足 CHECK 条件）",
    );
    expect(s("constraint failed: FOREIGN KEY constraint failed (1811)")).toContain("外键约束冲突");
    expect(s("constraint failed: PRIMARY KEY must be unique (1555)")).toContain("主键冲突");
    expect(s("constraint failed: UNIQUE constraint failed: cmp.k1, cmp.k2 (2067)")).toBe(
      "唯一约束冲突：「cmp.k1, cmp.k2」的值已经存在",
    );
  });

  it("语法错误：near 带词、不带词、不完整的输入、无法识别的符号", () => {
    const s = (m: string) => explainError(m).summary;
    expect(s('SQL logic error: near "SELEC": syntax error (1)')).toBe("SQL 语法错误：出问题的地方在「SELEC」附近");
    expect(s('SQL logic error: near "": syntax error (1)')).toBe("SQL 语法错误：语句不完整或结尾处有多余的内容");
    expect(s("SQL logic error: incomplete input (1)")).toBe("SQL 语句不完整：可能少了结尾的关键字、括号或引号");
    expect(s("SQL logic error: unrecognized token: \"'a''\" (1)")).toBe(
      "无法识别的符号「'a''」（多半是引号没有成对闭合）",
    );
    expect(s('SQL logic error: unrecognized token: "$" (1)')).toBe("无法识别的符号「$」");
  });

  it("对象不存在 / 已存在 / 列名不明确", () => {
    const s = (m: string) => explainError(m).summary;
    expect(s("SQL logic error: no such function: nosuchfn (1)")).toBe("函数不存在：「nosuchfn」（SQLite 没有这个函数，或名字拼写不对）");
    expect(s('SQL logic error: no such table: weird: name (1)')).toBe("表不存在：「weird: name」");
    expect(s('SQL logic error: table "weird (1)" already exists (1)')).toBe("表已存在：「\"weird (1)\"」");
    expect(s("SQL logic error: index i1 already exists (1)")).toBe("索引已存在：「i1」");
    expect(s("SQL logic error: ambiguous column name: x (1)")).toContain("列名不明确：「x」");
    expect(s("SQL logic error: table log has 1 columns but 2 values were supplied (1)")).toBe(
      "表「log」有 1 列，但提供了 2 个值",
    );
    expect(s("SQL logic error: 2 values for 1 columns (1)")).toBe("值的个数与列数不一致：给了 2 个值，但只列出了 1 列");
  });

  it("名字里带错误码样式的后缀不会被当成错误码吃掉", () => {
    expect(explainError("执行 SQL 失败: SQL logic error: no such table: weird (1) (1)")).toEqual({
      summary: "执行 SQL 失败: 表不存在：「weird (1)」",
      detail: "SQL logic error: no such table: weird (1) (1)",
    });
  });

  it("服务层前缀里的冒号、CHECK 表达式里的冒号空格都能正确拆分", () => {
    expect(explainError("打开数据库失败: database is locked (5) (SQLITE_BUSY)").summary).toContain(
      "打开数据库失败: 数据库被锁定",
    );
    expect(explainError("constraint failed: CHECK constraint failed: a: b > 0 (275)").summary).toBe(
      "检查约束冲突：a: b > 0（写入的值不满足 CHECK 条件）",
    );
  });

  it("error in view / trigger 里的内层消息递归翻译", () => {
    expect(explainError("执行 SQL 失败: SQL logic error: error in view vv: no such column: nosuchcol (1)").summary).toBe(
      "执行 SQL 失败: 视图「vv」的定义有问题：列不存在：「nosuchcol」",
    );
    expect(explainError("SQL logic error: error in trigger tga: no such table: main.tb (1)").summary).toBe(
      "触发器「tga」的定义有问题：表不存在：「main.tb」",
    );
  });

  it("事务相关", () => {
    const s = (m: string) => explainError(m).summary;
    expect(s("开启事务失败: SQL logic error: cannot start a transaction within a transaction (1)")).toBe(
      "开启事务失败: 已经在事务里，不能再开启新事务（先提交或回滚当前事务）",
    );
    expect(s("执行 SQL 失败: SQL logic error: cannot commit - no transaction is active (1)")).toBe(
      "执行 SQL 失败: 当前没有打开的事务，无法提交",
    );
    expect(s("执行 SQL 失败: SQL logic error: cannot VACUUM from within a transaction (1)")).toContain("VACUUM 不能在事务里执行");
  });

  it("不认识的驱动错误：说明里去掉分类前缀与错误码，原始消息完整保留", () => {
    expect(explainError("执行 SQL 失败: SQL logic error: some brand new message (1)")).toEqual({
      summary: "执行 SQL 失败: some brand new message",
      detail: "SQL logic error: some brand new message (1)",
    });
  });

  it("不是驱动消息的（服务层自己的中文提示）原样返回", () => {
    expect(explainError("目标文件已存在")).toEqual({ summary: "目标文件已存在", detail: null });
    expect(explainError("已存在同名对象 \"a\"")).toEqual({ summary: "已存在同名对象 \"a\"", detail: null });
    expect(explainError("一次只能执行一条 SQL 语句")).toEqual({
      summary: "一次只能执行一条 SQL 语句",
      detail: null,
    });
    expect(explainError("")).toEqual({ summary: "", detail: null });
  });

  it("探针采集的其余真实消息都能识别（说明里有中文，原始消息完整保留）", () => {
    const real = [
      "执行 SQL 失败: SQL logic error: no such index: nosuchidx (1)",
      "执行 SQL 失败: SQL logic error: no such trigger: nosuchtrg (1)",
      "执行 SQL 失败: SQL logic error: no such view: nosuchview (1)",
      "执行 SQL 失败: SQL logic error: no such window: w (1)",
      "执行 SQL 失败: SQL logic error: no such module: nosuchmodule (1)",
      "执行 SQL 失败: SQL logic error: no such collation sequence: nosuchcoll (257)",
      "执行 SQL 失败: SQL logic error: no such savepoint: nosuch (1)",
      "执行 SQL 失败: constraint failed: FOREIGN KEY constraint failed (787)",
      "执行 SQL 失败: constraint failed: FOREIGN KEY constraint failed (1811)",
      "执行 SQL 失败: SQL logic error: cannot rollback - no transaction is active (1)",
      "执行 SQL 失败: SQL logic error: wrong number of arguments to function instr() (1)",
      "执行 SQL 失败: SQL logic error: misuse of aggregate function count() (1)",
      "执行 SQL 失败: SQL logic error: aggregate functions are not allowed in the GROUP BY clause (1)",
      "执行 SQL 失败: SQL logic error: HAVING clause on a non-aggregate query (1)",
      "执行 SQL 失败: SQL logic error: AUTOINCREMENT is only allowed on an INTEGER PRIMARY KEY (1)",
      "执行 SQL 失败: SQL logic error: Cannot add a PRIMARY KEY column (1)",
      "执行 SQL 失败: SQL logic error: object name reserved for internal use: sqlite_x (1)",
      '执行 SQL 失败: SQL logic error: generated column loop on "b" (1)',
      "执行 SQL 失败: SQL logic error: generated columns cannot be part of the PRIMARY KEY (1)",
      "执行 SQL 失败: SQL logic error: 1st ORDER BY term out of range - should be between 1 and 2 (1)",
      "执行 SQL 失败: SQL logic error: sub-select returns 2 columns - expected 1 (1)",
      "执行 SQL 失败: SQL logic error: row value misused (1)",
      "执行 SQL 失败: SQL logic error: malformed JSON (1)",
      "执行 SQL 失败: SQL logic error: view vok may not be altered (1)",
      "执行 SQL 失败: SQL logic error: not authorized (1)",
      "执行 SQL 失败: SQL logic error: unable to identify the object to be reindexed (1)",
      "执行 SQL 失败: missing argument with index 1",
      '执行 SQL 失败: missing named argument "name"',
      "执行 SQL 失败: unable to open database file: unable to open database: a: b.db (14)",
      "查询表结构失败: database is locked (5) (SQLITE_BUSY)",
    ];
    for (const m of real) {
      const r = explainError(m);
      expect(r.detail, m).not.toBeNull();
      expect(r.summary, m).toMatch(/\p{Script=Han}/u);
      expect(r.detail, m).not.toMatch(/\p{Script=Han}/u);
    }
  });

  it("describeError 接受任意 thrown 值", () => {
    expect(describeError(new Error("执行 SQL 失败: SQL logic error: no such column: nope (1)")).summary).toBe(
      "执行 SQL 失败: 列不存在：「nope」",
    );
    expect(describeError(undefined)).toEqual({ summary: "未知错误", detail: null });
  });
});
