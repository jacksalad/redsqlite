# AGENTS.md — RedSQLite 开发指南

供 AI 代理（或新成员）快速接手本项目。改代码前请先读「架构不变量」与「已知坑」。

## 项目概述

精简版 Navicat，**仅支持 SQLite** 的轻量桌面客户端。优先 Windows 11（含 ARM64 交叉构建）。
技术栈：**Wails v3 (beta) + React 19 + TypeScript + Vite + Go**，驱动 `modernc.org/sqlite`（纯 Go，无 CGO）。
原则：**每连接单文件、默认安全优先、无主键表默认只读、DDL 由后端生成**。
版本状态：**V3.1 已完成**（V2.0：结构编辑+触发器；V2.1：多数据库 Tab；V2.2：主题/只读打开/ARM64；V2.3：设计器外键与生成列/索引创建/SQL 补全；V2.4：表重建引擎；V2.5：Excel 导入导出/数据库备份/BLOB 增强/复制行；V3.0：大整数精度/视图设计器/列筛选构建器/排序游标分页/复合外键重建/重建进度/跨连接传输；V3.1：打开数据库子窗口——最近列表优先）。**体验优化批次（2026-12，随 v1.2.0 发布）**：SQL 页执行粒度与报错定位、长任务统一可取消、导入增强（新表/编码/分隔符）、网格键盘与多行编辑、对象树搜索/列节点/影子表折叠、打开方式（新建库/启动参数/单实例/拖放）、单元格查看器、重建与传输透明度、错误提示与 SQLite 错误中文化、会话恢复、手动事务可见化、模板残留清理。

## 环境版本（三者必须保持一致，已固定）

| 组件 | 版本 |
|---|---|
| wails3 CLI / Wails Go 库 / @wailsio/runtime | v3.0.0-beta.12 |
| Go / Node | 1.26.1 / 22.19.0 |
| modernc.org/sqlite | v1.44.3 |
| github.com/xuri/excelize/v2 | v2.11.0 |
| React / Zustand / @uiw/react-codemirror / lucide-react | 19.x / 5.x / 4.x / 1.x |

升级 Wails 时三处要同步升级，否则 bindings 生成/运行时不兼容。

**本机实际（2026-12 实测）**：wails3 CLI 已是 v3.0.0-beta.34、Go 工具链 1.27——CLI 与库版本不一致时不要跑 `wails3 task build` / `wails3 dev`，按「常用命令」里的手工步骤构建；`wails3 generate bindings` 与 `wails3 generate syso` 两个子命令与库版本无关，照常使用。

## 常用命令

```bash
wails3 dev                                    # 开发模式（热重载）
wails3 task build                             # 生产打包 → bin/redsqlite.exe
wails3 task build:arm64                       # 交叉编译 Windows ARM64 → bin/redsqlite-arm64.exe
wails3 task package                           # NSIS 安装包 → bin/RedSQLite-amd64-installer.exe
                                              # （需 makensis 在 PATH；NSIS 装在 C:\Program Files (x86)\NSIS）
go test ./domain/... ./internal/... ./repository/... ./services/...   # 后端测试
cd frontend && npx tsc --noEmit               # 前端类型检查
cd frontend && npm run build                  # 仅构建前端

# 版本号：Taskfile.yml 的 APP_VERSION、build/windows/info.json、build/windows/nsis/project.nsi 的
# INFO_PRODUCTVERSION 三处同步改（info.json 用四段式 2.5.0.0，语言键必须是 "0409"；project.nsi 用三段式），
# APP_VERSION 经 -ldflags 注入 main.appVersion。

# 改了 Go 服务的方法签名/新增服务后，重新生成 TS bindings：
wails3 generate bindings -clean=true -ts -i   # 输出到 frontend/bindings（勿手改，勿提交前删除）

# CLI 与库版本不一致时的手工构建（等价于 wails3 task build / build:arm64 / package）：
cd frontend && npm run build                     # 1) 前端
cd build && wails3 generate syso -arch amd64 -icon windows/icon.ico \
  -manifest windows/wails.exe.manifest -info windows/info.json -out ../wails_windows_amd64.syso
cd .. && go build -tags production -trimpath -buildvcs=false \
  -ldflags "-w -s -H windowsgui -X main.appVersion=1.2.0" -o bin/redsqlite.exe . && rm -f *.syso
cd build/windows/nsis && makensis -DARG_WAILS_AMD64_BINARY='<仓库>\bin\redsqlite.exe' project.nsi
#   第 2 步生成资源对象（图标/版本信息/DPI 清单），不做的话 exe 能跑但没有这些；ARM64 换成
#   -arch arm64 + GOARCH=arm64，产物改名 bin/redsqlite-arm64.exe；第 4 步输出 bin/RedSQLite-amd64-installer.exe

# 图标流水线（改 icons/redsqlite.svg 后）：
# 1) Chrome 渲染 512px 透明底 PNG（--default-background-color=00000000 必须带，否则白底！）
# 2) 覆盖 build/appicon.png
# 3) cd build && wails3 generate icons -input appicon.png -windowsfilename windows/icon.ico
#    （darwin icns 报错可忽略，Windows 部分会写出）
# 4) wails3 task build 重新打包
```

提交规范：作者用 `-c user.name="RedJACK" -c user.email="redjack@local"`，中文提交信息。

## 目录结构与调用链

```text
main.go               窗口 + 12 个服务注册（勿在服务外再建全局状态）；单实例、启动参数、
                      文件拖放都在这里接线（体验优化 6）
domain/               领域模型（JSON 标签即前端字段名；tableop.go = 结构操作模型，
                      session.go = 工作现场）
internal/
  identifier/         标识符安全引用（防注入）：新建名字走 ValidateAndQuote 字符白名单，
                      引用已有对象用 QuoteExisting，Sanitize/Clip 生成派生名；
                      所有表名/列名必须过这里
  sqliteutil/         SQL 规范化/分类/多语句拆分(SplitStatements，触发器体感知)/
                      CTE 主语句识别(skipCte)/危险检测/写入带 RETURNING 识别(IsWriteReturning)/
                      冲突时回滚识别(RollsBackOnConflict)/日志用字面量遮蔽(MaskLiterals)
  schemadsl/          DDL 生成器（ALTER/CREATE TABLE，V2.0：SQL 唯一来源在后端；
                      BuildCreateTableRebuild = 表重建专用，可带 STRICT 表选项）
  cell/               单元格值 <-> JSON 编解码（BLOB/截断/bigint 标记，V3.0 含大整数）
  exporter/           CSV/JSON/XLSX 流式导出（临时文件 + 改名落盘；CSV 公式注入转义、
                      XLSX 单元格截断计数）
  tabular/            CSV/XLSX 共用导入模型与事务导入引擎（V2.5；体验优化 3：编码/分隔符、导入到新表）
  csvimport/          CSV 解析（BOM/编码/分隔符识别，引擎在 tabular）
  xlsximport/         Excel 解析（excelize，工作表/预览/导入）
  logging/            slog 落盘到 %APPDATA%\RedSQLite\logs（5MB 启动轮转；
                      控制台输出经 bestEffortWriter，无控制台的正式包不影响落盘）
  appdata/            设置、最近打开与工作现场 session.json（%APPDATA%\RedSQLite\*.json；
                      原子写入、损坏文件隔离）
  taskreg/            长任务登记表（体验优化 2：Start/Cancel/CancelConn，清单变化经回调通知）
repository/           唯一允许触碰 *sql.DB 的层；Store 是多连接注册表（V2.1），
                      仓储按 connID 绑定构造（NewXxxRepository(store, connID)）；
                      ExportConn = 导出用的读连接（WAL/只读库给独立连接，否则主连接本身）；
                      openError = 打开失败按结果码归类（被占用 ≠ 损坏）；
                      transfer_repository.go = 跨连接传输引擎（V3.0）
services/             Database/Schema/Data/Query/Export/Import/File/Recent/Settings/Transfer/Task/Session，
                      暴露给 Wails；连接型方法一律以 connID 为首参；
                      redesign.go = 表重建引擎（V2.4，V3.0 分块进度）；
                      view_designer.go = 视图设计器（V3.0）；
                      transfer_service.go = 跨连接传输（V3.0）；
                      file_service.go = BLOB 查看器的文件读写与对话框（V2.5）；
                      open_methods.go = 待打开文件队列 / 新建数据库 / 拖放（体验优化 6）；
                      task_service.go = 任务清单与中止；session_service.go = 工作现场的读写（清洗后落盘）
frontend/src/
  api/                bindings 薄封装（组件禁止直接 import bindings；连接型 API 以 connId 开头）
  stores/             connections(多连接+最近+事务标记)/tabs(按连接归属)/settings/toast(四档)/
                      task(长任务清单)/ui（Zustand）
  components/         DataGrid（核心网格）/SchemaTree(搜索/列节点/影子表折叠)/
                      ConnectionTabs(数据库 Tab 条 + 事务标记 + 关闭确认)/
                      OpenDatabaseModal(打开数据库子窗口，V3.1)/
                      TabPanes(Tab 保活容器：全部常驻挂载，只显示激活的)/
                      TaskIndicator(长任务清单，可中止)/ErrorBanner(错误横幅：中文说明 + 原文)/
                      TableOpFlow(结构操作弹窗流程)/CreateTableModal/CreateIndexModal/
                      RedesignModal(表重设计)/DdlModal/ContextMenu/ImportWizard(CSV+Excel)/
                      CellViewerModal(单元格查看器：BLOB 与长文本)/ViewDesignerModal(视图设计器，V3.0)/
                      TransferWizard(跨连接传输向导，V3.0)/TabsBar/Modal 等
  pages/              Welcome/TableData(列筛选构建器，V3.0)/Structure/Query
                      （三个 Tab 页面都接收 active prop：所在 Tab 是否激活）
  utils/              sqlFormat.ts / theme.ts(主题解析+useResolvedTheme) /
                      useOnReactivate.ts(Tab 切回时的回调) /
                      blobkind.ts(图片魔数识别) / history.ts / constants.ts(事件名等共享常量) /
                      rowCount.ts(行数统计复用判定) / tabFocus.ts(内容区可见的 Tab) /
                      settingsInput.ts(数字输入规整) / importMapping.ts(导入的必填映射判定) /
                      cellInput.ts(编辑输入按列亲和性回传) / gridCopy.ts(复制单元格/行) /
                      sqlTarget.ts(光标所在语句) / sqlLocate.ts(报错词映射回编辑器) /
                      sqlError.ts(SQLite 报错中文化：summary + detail) /
                      session.ts(工作现场的保存与恢复) / openFiles.ts(待打开文件队列 + 启动链) /
                      cellView.ts(查看器的 JSON 美化/十六进制/文本判定) /
                      importOptions.ts(编码与分隔符选项) / taskEvents.ts + taskView.ts(长任务) /
                      treeColumns.ts(树节点展开时补加载列) / redesignFks.ts(现有外键按 id 聚合)
icons/redsqlite.svg   图标矢量源
```

数据流：React 组件 → src/api（带 connId）→ frontend/bindings（生成）→ Go services（connID 首参）→ repository（按连接构造）→ database/sql → SQLite。

## 架构不变量

1. **分层**：服务不直接持有/使用 `*sql.DB`，一律通过 `repository.Store` 的方法；**唯一例外**是导入/导出引擎（`internal/exporter`、`internal/tabular` 及 csvimport/xlsximport，V2.5）：服务经 `Store.DB(connID)` 取出连接交给引擎执行，SQL 全部在引擎内生成，服务层仍不得手写 SQL（见不变量 12）。仓储不缓存跨请求状态，每次调用由服务层按 connID 构造。
2. **多连接**（V2.1）：`Store` 是连接注册表（`map[connID]*Conn`），每连接独立 `*sql.DB` 且 `SetMaxOpenConns(1)`、独立取消 context；**同一路径必须复用同一连接**（`byPath` 索引，否则两个连接互相锁死 SQLITE_BUSY）。连接级 PRAGMA（busy_timeout/foreign_keys/可选 WAL）通过 DSN `_pragma` 参数设置，不是 Exec。只读打开 = 文件不可写 **或** 用户显式勾选（`Open(path, enableWAL, forceReadOnly)`）；只读连接不设置 `journal_mode`（切换日志模式要改写文件头，在 `mode=ro` 连接上会失败，被误报成"文件可能已损坏"）。
3. **SQL 安全**：值一律参数绑定；标识符一律经 `internal/identifier` 引用后再拼接（PRAGMA 无法参数绑定）。**两类名字两种规则**：用户新建的名字（建表/改名/新列/新索引/传输目标表）走 `ValidateAndQuote` 字符白名单；引用数据库里**已有**的对象（浏览、排序、筛选、编辑、导出、ALTER 的目标表/列、FK 引用、表重建保留的列）走 `QuoteExisting`——只要求非空且不含控制字符，因为经 SQL 页或外部工具建出的 `count+1`、`金额（元）`、`a[0]` 都是合法列名，字符白名单会把它们挡在界面之外；安全性由双引号转义保证，不依赖字符白名单。由已有名字派生的新名字（重建临时表名、自动索引名）先 `identifier.Sanitize` + `Clip`（替换白名单以外字符、按字符边界截断）。能按表结构校验列名时必须校验：SQLite 对匹配不到任何列的双引号标识符会退回成字符串字面量（DQS 兼容特性），不校验会把列名本身当成数据返回（见 `GetCellBlob`）。**结构编辑 DDL 只能由 `internal/schemadsl` 生成**：默认值只接受字面量白名单（数字/'文本'/x'十六进制'/NULL），表达式默认值拒绝分号与注释（防语句拆分注入）；前端只展示 SQL，不得自行拼接。
4. **行定位**：主键 → 无主键 rowid 表回退 `rowid`（结果集注入 `__rowid__` 列，见 `identifier.RowidName` 与前端 `utils/constants.ts`）→ 视图/WITHOUT ROWID 只读。主键列与 `__rowid__` 禁止 UI 编辑。客户端传来的行定位键由后端校验（`repository.checkRowKeys`）：键集合必须恰为该表的定位列，多传/少传/换成普通列一律拒绝——否则 `UPDATE/DELETE … WHERE 普通列 = 值` 会一次改动多行。
5. **语句边界**：单条走 `QueryService.Execute`（`sqliteutil.ValidateSingle`，多语句拒绝）；多条走 `ExecuteBatch`（`SplitStatements` 拆分 → 单事务逐条执行 → 任一失败整体回滚 → 逐条返回结果）。批量内禁止显式事务控制（BEGIN/COMMIT 等，`IsTransactionControl` 检测）；VACUUM 等无法在事务内运行的语句只能单条执行。`SplitStatements` 识别触发器体（`CREATE [TEMP] TRIGGER … BEGIN … END`：体内分号与 `CASE … END` 都不算语句边界，引号内的关键字不计数），带体的 CREATE TRIGGER 单条、多语句均可执行；引号标识符（含 `[a;b]` 方括号形式）内的分号同样不算边界。带 `RETURNING` 的写入（`sqliteutil.IsWriteReturning`）按查询执行以取回返回行，`RowsAffected` = 返回行数（前端同时展示"返回 N 行 · 写入 N 行"）；导出会重新执行 SQL，这类语句在导出入口直接拒绝（后端 `ExportQueryResult` 与前端 QueryPage 各一道）。**SQL 页的执行粒度（体验优化 1）**：有选区执行选区，否则执行光标所在语句，`Ctrl+Shift+Enter` 才是整个编辑器——语句区间由后端 `QueryService.StatementSpans` 按原文划定（与 `SplitStatements` 同一套 `scanSpans`，规则不会分叉），前端 `utils/sqlTarget.ts` 只负责把光标落进区间；报错时把消息里的词映射回编辑器（`utils/sqlLocate.ts`：`near "X"` / `no such column: X` 等按整词回找，跳过注释与字符串字面量），**定位必须用驱动的原始消息**（见不变量 20）。
6. **单元格编码**：BLOB/超长文本/超 JS 安全整数范围（±2^53-1）的 int64 经 `internal/cell` 转标记对象（`{__kind:"blob"...}` / `{__kind:"bigint", str:"十进制字符串"}`），前端 `types/index.ts` 的 `isBlobMarker/isTruncatedMarker/isBigintMarker` 对应判别；改一处必须同步另一处。前端编辑超范围整数字符串时原样回传（禁止 `parseInt` 丢精度），由 SQLite 列亲和性转换。**编辑输入按列亲和性回传**（`utils/cellInput.ts`，单元格编辑与新增行共用）：TEXT 亲和列原样回传（输入 `007` 存的就是 `007`），其余列把数字样式的输入转成数字再交给 SQLite 转换。
7. **写操作安全**：多行删除/多语句/表格导入（CSV/Excel 同引擎）/复制行都走事务；危险 SQL 检测**只在后端**（`QueryService.Preview` → `sqliteutil.AnalyzeDangerous`，逐条返回），前端 QueryPage 用 Preview 结果做确认弹窗——不要再新建前端副本（V1.1 前的 `sqlDanger.ts` 已删除）。`WITH` 开头的语句按 **CTE 之后的主语句**判断（`sqliteutil.skipCte`，`Classify` 同理）：`WITH … DELETE/UPDATE/REPLACE` 是写入，CTE 体内的 WHERE 不算主语句的顶层条件；关键字比较一律忽略大小写。结构编辑同理：前端 `useTableOpFlow`/`CreateTableModal`/`RedesignModal` 只调后端 Preview/Apply，阻断原因（主键列/索引覆盖/外键引用/同名冲突/CHECK/生成列等）与提示都由后端返回。删列预检区分约束自动创建的索引（`origin = 'u'`：提示去「重新设计表」里去掉约束）与普通索引（`origin = 'c'`：提示先删索引）；外键引用的匹配要覆盖隐式引用（未写明被引用列 = 引用主键）并忽略 ASCII 大小写（`ForeignKeysReferencing`），`ALTER TABLE DROP COLUMN` 自己不查"被其他表引用"。**表重建（V2.4）必须走 `PreviewTableRedesign/ApplyTableRedesign`**：单事务 + 提交前 `PRAGMA foreign_key_check` 校验，范围 = 重建表 + 引用了它的表（`RedesignPlan.CheckTables`，为空时退回全库）——`foreign_key_check(表)` 只查该表上**定义**的外键（子表一侧），"别的表引用我"的失配必须单独查引用方；库里别处早已存在的历史违例与本次重建无关，不再阻断；`PRAGMA foreign_keys` 只能在事务外切换（事务内是 no-op），单连接保证无并发窗口。RENAME 阶段 SQLite 会重解析全库视图与触发器，悬空引用直接报错，所以以下对象一律**先删后建**：本表触发器、其他表上引用本表的触发器、**依赖视图**（直接或经其他视图间接引用本表；逆依赖序删、RENAME 后按依赖序按原文重建）、挂在依赖视图上的触发器与引用依赖视图的触发器。其余规则：虚拟表/影子表拒绝重设计（`PRAGMA table_list`）；STRICT 表重建成 STRICT（`schemadsl.BuildCreateTableStrict`，列类型限定 INT/INTEGER/REAL/TEXT/BLOB/ANY）；表与列都未改名时索引按原文回放，否则按 `PRAGMA index_xinfo` 的每列 COLLATE/DESC 重生成；列级 COLLATE 无法从系统表还原 → 阻断（表级 `UNIQUE (… COLLATE …)` 可由索引元数据还原，放行）；原表带 `ON CONFLICT` 子句、带 `DEFERRABLE`（`NOT DEFERRABLE` 除外）、或主键列带 `DESC` 时同样阻断（新建表 DDL 里还原不了这些子句，见 `unrecoverableConstraint`）；视图引用了被改名/删除的列、表改名且被视图/触发器引用 → 预览期阻断；被其他表外键引用的列不能改名/删除、被隐式引用主键（未写明被引用列）的外键要求主键不变 → 同样预览期阻断（否则引用方失配，只能等提交前报 SQLite 原始的 foreign key mismatch）。rowid 表的隐式 rowid 原样保留：拷数据显式带 `rowid`（`INSERT INTO tmp (rowid, …) SELECT rowid, …`），否则会被按拷贝顺序重新编号，而这类表正是靠 rowid 定位行；新设计含 INTEGER PRIMARY KEY（rowid 别名）或列名占用 rowid/_rowid_/oid 时无从保留。新增列靠逐行 `INSERT … SELECT` 回填默认值：旧列全被删掉又无从逐行回填时（WITHOUT ROWID 表，或新增列占用了 rowid/_rowid_/oid 名字）阻断。临时表名由已有表名经 `identifier.Sanitize` 派生，保留下来的列名按已有名字引用（`schemadsl.BuildCreateTableRebuild`）。表重建可以删除现有外键（`TableRedesign.DropForeignKeyIDs`，id 取自 `PRAGMA foreign_key_list`——**列级/表级外键的编号不按书写顺序**，前端 `utils/redesignFks.ts` 按 id 聚合复合外键的各行；未勾选删除的原样保留）；预览返回将重建的索引与触发器（`RedesignPreview.Indexes/Triggers`：改名时按新名字重新生成、由 UNIQUE 约束重建的注明原约束索引名）与将删除的外键，`RedesignModal` 展示这些对象的 DDL，并在有关闭前的脏检查（有未应用的修改先确认）。
8. **分页**：默认顺序走游标分页（rowid 或单列主键作游标，`WHERE key > cursor LIMIT n+1`）；**排序浏览（V3.0）也走游标**：排序列+游标列复合排序，`(a, b) > (?, ?)` row-value 比较（DESC 同步翻转方向），复合游标以 JSON 数组传输；**排序列可空且实际存在 NULL 时必须回退 LIMIT/OFFSET**（row-value 比较对 NULL 不成立会丢页，用 `LIMIT 1` 探测）；视图/复合主键仍回退 OFFSET。结构化筛选（V3.0 `domain.FilterCondition`）的 WHERE 拼接只在后端（列白名单 + 值参数绑定），`GetTableData` 与 `CountTableRows` 接同一套构造。`GetTableData` **不做** `COUNT(*)`，行数由前端异步调 `CountTableRows`（大表不阻塞翻页）；前端**复用**行数统计（`utils/rowCount.ts`）：只翻页/改排序/改每页行数时筛选没变，不再重新 COUNT，筛选变化、写操作、刷新（F5/切回 Tab）后才重新统计；在途的统计会被下一次取数打断（见下），所以取数返回时若仍有统计在途必须重新发起（`shouldRecount` 的 `pending`），否则页脚会停在"行数统计中"；筛选键变化时先把旧总数清空（旧数字对应的是另一个行集）。结构页 `GetTableStructure` 仍是按需同步计数。**被取代的浏览请求立即中断**：每连接只有一个句柄，慢请求跑着时同库其他请求一律排队，所以 `DataService` 登记进行中的取数请求（按 连接+表）与行数统计（按 连接）——同键的新请求到来时取消旧请求并返回 `ErrSuperseded`（前端本就按序号丢弃过期结果），新的取数请求还会中断该连接上过期的行数统计；其他表的请求互不干扰。结构元数据查询经 `SchemaRepository.ctx()` 带上连接的基础 context。网格行号是整表里的绝对序号（体验优化 9）：`DataGrid` 的 `rowNumberOffset` = (页码-1)×每页行数，页脚两种分页模式都显示"第 from-to 行"。
9. **前端状态分 store**：连接（含最近列表）/标签页/设置/Toast 各自独立，别合并成大对象。Tab 必须记录 `connId`；表/查询 Tab 只显示当前激活连接的（TabsBar 过滤），连接关闭联动清理其全部 Tab。**Tab 焦点只能落在激活连接的 Tab 上**：连接与 Tab 的激活分属两个 store，`connectionsStore.open/close` 改完连接后必须同步焦点（`focusConn` / 带接替连接的 `closeConnTabs`），`dropTabs` 的接替只在指定连接名下挑（`closeTab` 用被关 Tab 的连接），否则内容区会显示另一个库的页面而标签栏是空的；内容区再经 `utils/tabFocus.ts` 的 `visibleTabId` 守一道（激活 Tab 不属于激活连接时显示空状态）。`TabPanes` 在没有可见 Tab 时显示空状态提示。
10. **bindings 模型可空**：生成的 TS 类型里 slice 均为 `T[] | null`、行可能为 null，前端使用前必须过滤收窄（参考 TableDataPage 的 rows useMemo、QueryPage 的 items 收窄）。
11. **主题**（V2.2）：颜色一律走 `global.css` 的 CSS 变量（浅色 = `:root[data-theme="light"]` 覆盖），新增样式禁止硬编码颜色（`#fff` 反白文字除外）；CodeMirror 等命令式 API 用 `utils/theme.ts` 的 `useResolvedTheme()` 跟随 `data-theme` 属性变化。
12. **二进制内容传输**（V2.5）：前端 WebView 无本地文件权限，BLOB 完整内容与文件读写一律走 Base64（`domain.BinaryContent`），上限 32MB；列表里的 BLOB 标记只带 64KB 预览，查看/另存必须调 `GetCellBlob` 取完整数据。BLOB 单元格不能行内编辑（输入框里是 Base64 文本，回车提交会把 BLOB 替换成文本）：双击直接打开查看器（`DataGrid` 的 `onOpenBlob`）。表格导入双后端（CSV/XLSX）共用 `internal/tabular` 的事务引擎，服务层按扩展名路由，别在两处各写一份插入逻辑。**单元格查看器（体验优化 7）**：BLOB 与长文本都走 `components/CellViewerModal.tsx`（原 BlobViewerModal）——BLOB 有图片/文本/JSON 美化/十六进制/Base64 视图，可另存、从文件替换；超过 1MB 的文本在列表里是截断标记（`cell.MaxTextDisplayBytes`），全文经 `GetCellText` 取回（按字节 Base64 返回，`typeof` 不是 text 直接报错；另存得到的就是原始字节），可查看、另存、编辑全文（≤4MB，`Ctrl+Enter` 保存）。查看器里的 BLOB 不能转成文本编辑（回车提交会把 BLOB 替换成文本）。
13. **跨连接传输**（V3.0）：只允许在**两个不同连接**之间（`TransferService` 直接拒绝同连接——单连接下目标事务会占住唯一连接，读源数据死锁；同库复制引导用户走 SQL 页）。源/目标各是独立 `*sql.DB`、事务各自开，绝无跨库事务；引擎在 `repository/transfer_repository.go`（读一批→关闭→写一批，`[]byte` 立即拷贝）；DDL 按原文重建：建表语句用正则改写表名（四种引用形式，裸名允许非 ASCII 字符），索引/触发的 `ON <表>` 用词法扫描改写（`rewriteOnTarget`：跳过注释与引号、只认顶层关键字；触发器先找事件关键字再取其后第一个 ON，所以 `UPDATE OF "on"`、WHEN 子句和触发器体里的 JOIN … ON 都不会误判）；目标侧 foreign_keys 事务外切换；rowid/自增计数不复制（显式主键列值保留）。外键规则：目标名冲突与父表存在性判断用 `NameExistsFold`（`COLLATE NOCASE`，SQLite 标识符对 ASCII 大小写不敏感）；勾选数据时被引用的父表在目标库不存在 → 预览直接阻断（仅结构时给警告——复制期间外键关闭不会报错，但之后的 DML 会报 no such table）；改表名传输时 `REFERENCES <源表名>` 的自引用一并改写（`rewriteSelfReferences`）；复制完成后在目标事务内清点悬空引用（`countFKViolations`），有则照常提交并在结果里报 `fkViolations`，由前端提示。预览里的 `TargetCreateDDL/TargetIndexDDLs/TargetTriggerDDLs` 就是目标侧将执行的语句（表名与 `ON` 子句已改写；`TransferRepository.TargetDDL` 为 Preview 与 Apply 共用，不会两边不一致），向导直接展示，别再让用户去猜改写结果。
14. **进度事件**（V3.0）：长任务（表重建/传输）经 Wails 事件回报进度——Go `application.Get().Event.Emit(常量名, map)`，前端 `Events.On`（`@wailsio/runtime`），事件名常量在 Go 服务与 `utils/constants.ts` 两处对应；data 必须带连接 ID，前端按连接过滤防多库串扰；**单测环境 `application.Get()` 为 nil，必须判空**否则 panic。
15. **Tab 保活**：所有 Tab 常驻挂载（`components/TabPanes`：激活的包装层 `display: contents`、其余 `display: none`），切换不卸载、关闭才卸载，页面状态（页码/筛选/滚动/选中/查询结果）自然保留。页面通过 `active` prop 感知激活，因此：**window 级的快捷键监听必须先判断 `active`**（否则隐藏页也会响应，如 F5 会把每个表页都重取一遍）；需要"切回时刷新"用 `utils/useOnReactivate`（首次激活不算，挂载时页面自己会加载）；`DataGrid` 在隐藏时测不到行高，测到 0 不得更新（否则虚拟滚动的行切片变空，重新显示后永久空白）；`Modal` 的 Esc 关闭栈忽略不可见的弹窗。
16. **导出与配置落盘**：导出一律先写同目录临时文件再 `os.Rename` 覆盖目标（失败或被取消不留半截文件，原有文件保持原样）；excelize `SaveAs` 按扩展名选格式，临时文件名必须保留原扩展名。CSV 默认转义公式前缀（`exporter.Options.EscapeFormulas`；设置项 `exportRawCSV` 是**反向布尔**——旧 settings.json 没有这个键，零值必须是安全的一侧），只转义 TEXT 值与表头（BLOB 的 Base64 可能以 `+` 开头），`+`/`-` 开头的纯数字放行。XLSX 单元格按 32767 个 UTF-16 单元截断并在 `Result.Truncated` 计数，前端据此提示改用 CSV/JSON；非有限浮点（Inf/NaN）以字符串写出；浮点数用普通计数法（`formatFloat`）。`appdata` 的 JSON 同样原子写入（`writeJSON`），解析失败的文件挪成 `.corrupt` 并回落默认值（`quarantine`），保存失败时内存与磁盘都保持原样。失败的 SQL 写日志前先过 `sqliteutil.MaskLiterals`（字符串/BLOB 字面量与 ≥7 位整数换成占位符）。查看器"另存为"同样原子写（`writeFileAtomic`）：目标正被其他程序打开时失败，原文件保持原样。
17. **长任务统一**（体验优化 2）：导出、导入、表重建、传输、行数统计、查询全部登记到 `internal/taskreg.Registry`（`Start(kind, connID, label, parent)` 返回任务 ctx，`Cancel(id)` / `CancelConn(connID)`），清单变化经事件推给前端（`utils/taskEvents.ts` → `stores/taskStore.ts` → `components/TaskIndicator.tsx`，可逐个中止）；新增的可取消长任务必须登记进去，不要另起无法中止的 goroutine。导出走 `Store.ExportConn`：WAL 库与只读库拿到一个独立的读连接（导出不占主连接，导出期间浏览照常），回滚日志模式的可写库仍返回主连接本身（独立读连接会让主连接的写入等到 busy_timeout 超时），调用方必须在结束后调 `release`。
18. **表格导入的编码与新表**（体验优化 3）：`tabular.ImportRequest.Encoding` 为空 = 自动（BOM → UTF-8/UTF-16；无 BOM 且开头不是合法 UTF-8 → GBK，中文 Windows 的 Excel 导出的 CSV 就是这种），也可指定 utf-8/gbk/utf-16；`Delim` 为空 = 自动识别逗号/分号/制表符，否则必须是单个字符（`"\t"` = 制表符）。`NewTable` 非空时先建表再导入，二者在同一个事务里（任一步失败都回滚）；建表语句由服务层经 schemadsl 生成后放进 `CreateSQL`（`json:"-"`，客户端无法注入 SQL），前端只传表名与列定义。
19. **打开数据库的入口与工作现场**（体验优化 6、10）：启动参数、第二个实例（`application.Options.SingleInstance`，UniqueID 按可执行文件目录派生，后启动的进程把参数交给已有实例后以 0 退出）、窗口拖放（`EnableFileDrop` + 根节点 `data-file-drop-target`）三条路都由 Go 侧登记进 `DatabaseService` 的同一个队列（`AddOpenFiles` → 事件 `database:openFiles` → 前端 `utils/openFiles.ts` 的 `drainOpenFiles` 取走；拖进来的不是数据库文件时经 `app:notice` 事件提示）。启动链固定为：设置加载完 → 恢复上次的工作现场（`utils/session.ts`）→ 取走队列里的文件（参数里的文件加在恢复出来的连接之后）→ **恢复完才开始自动保存**（App 的 `sessionReady`），否则启动瞬间的"什么都没打开"会把上次的现场覆盖掉。`session.json` 记的是打开的库（含只读标记，恢复时保持只读）、激活的库、SQL 页签草稿（标题 + 正文 + 是否当前页签；空页签不算草稿，表数据页不恢复）；后端 `SessionService.Save` 清洗后原子落盘（去重、限 20 个库 / 100 个页签 / 每条草稿 1MB，写失败只记日志）。设置项 `disableSessionRestore` 关闭恢复（反向布尔，旧 settings.json 没有这个键时零值落在"恢复"一侧）。新建空库走 `PickNewDatabasePath` + `CreateDatabaseFile`：正在本应用里打开的文件不能覆盖，确认覆盖时连带删掉 -wal/-shm/-journal。
20. **错误提示**（体验优化 9）：Toast 四档——`error` 不自动消失、带复制按钮（同屏最多 5 条，内容相同的不叠加，≥3 条时出现"全部关闭"）；`warn`（输入或前提不满足的提醒，5 秒）、`success` / `info`（3 秒）自动消失。**操作失败用 `toastError`，"名称不能为空""请先执行查询"这类提醒用 `toastWarn`**——别把提醒也做成常驻的红条。SQLite 的英文报错在前端翻译（`utils/sqlError.ts`，规则里的消息格式都是探针从驱动实测的，不是照文档抄的）：返回 `summary`（中文说明，保留服务层的中文前缀）+ `detail`（驱动原始消息），页面内的错误一律用 `components/ErrorBanner` 展示这两行，批量结果的列表里显示 summary、悬停看原文。`getErrorMessage` 不改动消息，**`locateError` 以及任何按消息文本判断的逻辑必须继续用原始消息**。打开数据库失败按结果码归类（`repository.openError`）：只有 IOERR / CORRUPT / NOTADB 才说"文件可能已损坏"——被别的连接排他锁住时等满 busy_timeout 的 SQLITE_BUSY、文件打不开都不是损坏。
21. **手动事务可见化**：SQL 页单条执行 `BEGIN` 是允许的，之后连接就停在事务里——之后的修改（含网格里的编辑）都归这个事务，随后的 ROLLBACK 会一并撤掉，事务期间别的程序也写不了这个库，所以界面上必须看得见。`QueryService.trackTx` 按执行过的事务控制语句推算"是否在事务里"（BEGIN → 开；COMMIT / END / 不带 TO 的 ROLLBACK → 关；不在事务里时 SAVEPOINT 会开启一个），失败时用报错原文纠正（"within a transaction" → 开，"no transaction is active" → 关）；`INSERT/UPDATE OR ROLLBACK` 违反约束时 SQLite 连事务一起回滚、报错原文却与普通约束冲突一模一样，靠 `sqliteutil.RollsBackOnConflict` 看语句本身识别。结果随 `QueryResult.InTransaction` 回到前端，存进 `connectionsStore`（`Connection.inTransaction`）。前端三处呈现：SQL 页状态行的常驻提示条（提交 / 回滚按钮）、连接标签上的"事务"标记、关闭有未提交事务的连接前确认（`requestClose` → `uiStore.pendingClose` → `CloseConnectionConfirm`）——工具栏与连接标签的 × 都走 `requestClose`，不要直接调 `close`。已知偏差：RELEASE 最外层保存点等于提交，但推算不知道保存点层级；触发器里 `RAISE(ROLLBACK, …)` 其实已把事务回滚，报错原文却与 `RAISE(ABORT)`（事务仍在）无法区分——都是 `constraint failed: <消息> (1811)`，这时宁可多显示一个标记也不漏掉真开着的事务。两种情况都要等下一条报错才纠正（只是多一个标记，不会丢数据）。
22. **网格键盘与对象树**（体验优化 4、5）：`DataGrid` 的键盘光标——方向键移动（Ctrl+方向键到头）、Home/End、PageUp/PageDown；Enter / F2 进入单元格的主操作（BLOB → 查看器；截断的长文本 → 查看器；其余可编辑列 → 编辑）；Shift+Enter 打开文本查看器；Esc 清光标；空格勾选；Ctrl+C 复制光标单元格、Ctrl+Shift+C 复制勾选的行。编辑框是 textarea：多行值 Enter 换行、Ctrl+Enter 提交，单行值仍是 Enter 提交、Shift+Enter 换行。新增行时单列 INTEGER 主键可以显式填值（留空才自动取）。对象树：搜索框按表名/视图名过滤；展开表节点看列（`utils/treeColumns.ts` 的不变量 effect——`expanded` 或缓存变化时补加载缺的列，加载失败给重试按钮；**不要只在点击事件里加载**，结构刷新后缓存清空会卡在"加载字段中…"）；影子表（`PRAGMA table_list` 的 shadow）折叠成一组，数据页只读（提示语与"缺少行定位字段"区分开）。

## 已知坑（本项目实测）

- `go build ./...` 会把 `build/ios` 模板包拉进来而失败；构建请指定包列表或直接 `wails3 task build`。
- **`PRAGMA` 列数/列序坑**：`index_list` 返回 5 列（seq,name,unique,origin,partial，origin 是文本）；`foreign_key_list` 返回 **8 列**且 **on_update 在 on_delete 前**（id,seq,table,from,to,on_update,on_delete,match）；`table_xinfo` 是 **pk 在 hidden 前**（cid,name,type,notnull,dflt_value,pk,hidden）；`index_xinfo` 返回 6 列（seqno,cid,name,desc,coll,key）——**只有 key=1 的行是键列**，辅助列 key=0（rowid 表上每个索引都隐含一个 cid=-1 的 rowid 辅助列，别据此判成表达式索引），键列 cid<0 才是表达式/显式 rowid；`table_list` 返回 6 列（schema,name,type,ncol,wr,strict），type ∈ table/view/virtual/shadow——Scan 必须按实际列序全收，少收直接报错 `expected N destination arguments`。
- **索引/主键的排序选项**：`CREATE INDEX … (a COLLATE NOCASE DESC)` 的 COLLATE/DESC 只记录在 `index_xinfo` 里，按列名重生成索引会静默丢掉它们；`table_info.dflt_value` 是建表语句里的默认值原文（表达式默认值不带最外层括号）。
- `GetObjectSQL` 查询 sqlite_master 时过滤了 `sqlite_%` 前缀，查自动索引（sqlite_autoindex_*）会得到"不存在"；`DropIndex` 用前缀预判解决。
- `database/sql` 扫描任意值时 TEXT→string、BLOB→[]byte（modernc），行内值必须立即 `cell.Encode` 拷贝，否则 []byte 在下次 Next 后失效。
- SQLite 的 `ALTER TABLE ADD COLUMN` 限制（schemadsl 已前置校验）：不能加 PK/UNIQUE 约束列、默认值不能是表达式/CURRENT_TIMESTAMP、NOT NULL 必须有非 NULL 默认值。`DROP COLUMN` 对主键/被索引/被外键引用的列失败——服务层预检给出中文原因，别让 SQLite 原始报错直出。
- `RENAME TABLE` 在 foreign_keys=ON（本项目 DSN 默认）下会自动改写引用它的外键/视图/触发器定义，预览弹窗必须提示用户。
- `ALTER TABLE ... RENAME` 会**重解析全库触发器与视图**：任何触发器（含其他表上的）或视图引用了正被改名的表（或引用了它的不存在列）都会报 "error in trigger X: …" / "error in view X: …" —— 表重建必须把本表触发器与引用本表的触发器都先删后建（见 services/redesign.go）。视图同理：漏掉**间接依赖**的视图（视图套视图）一样在 RENAME 报错；`DROP VIEW` 会**连带删除挂在该视图上的触发器**（INSTEAD OF），要记下来重建。**`DROP TABLE` 不一样（2026-12 复测，SQLite 3.51）**：它不报错，直接把表删掉、留下悬空的视图与触发器，之后随便一次 `ALTER TABLE … RENAME` 才炸出 `error in view`——所以删表预检靠 `ObjectsReferencing` 的文本扫描给警告，表重建也坚持"先删后建依赖对象"的保守做法。
- `PRAGMA table_xinfo` 的 hidden>0 只能识别 FTS5 这类有隐藏列的虚拟表；R-Tree 等虚拟表没有隐藏列，会被当成普通表——判断虚拟表用 `PRAGMA table_list` 的 type（virtual/shadow）。
- `PRAGMA foreign_key_check` 可以在事务内运行，表重建用它做提交前校验；`PRAGMA foreign_key_check(表)` **只检查该表上定义的外键**（子表一侧）——父表一侧的失配（被引用的列改名/删除后）要查引用方那张表，`check(父表)` 对此返回空；`PRAGMA foreign_keys` 在事务内是 no-op，只能事务外切换。
- **标识符与 DQS 兼容特性**：SQLite 对匹配不到任何列的双引号标识符会退回成字符串字面量（`SELECT "nope" FROM t` 返回 `'nope'`），所以"列名安全引用"不等于"列名存在"——按客户端传来的列名取值前要对照表结构校验（`UpdateCell`/`InsertRow`/`GetCellBlob` 都这么做），否则写错列名会把列名本身当成数据返回。
- **ctx 取消的边界（2026-12 实测，modernc v1.44）**：取消能立即打断执行中的语句（400 万行的 COUNT 扫描 765ms → 取消后 101ms 返回，连接随即可用），但**打不断等锁**——busy handler 的等待循环不看中断标志，仍要等满 busy_timeout（5 秒）才返回；`db.Close()` 也不等在途查询（立即返回，底层句柄到查询结束才释放）。所以"带 ctx"解决的是慢扫描排队，不是锁等待。
- AUTOINCREMENT 只允许精确 `INTEGER PRIMARY KEY`（`INT` 都不行）；复合主键要渲染成表级 `PRIMARY KEY (...)`。
- lucide-react 1.x 没有 `FileBinary` 图标（用 `Binary`）；新增图标先确认导出名。
- Wails beta.12：`SaveFileDialog` 没有 `SetTitle`（用 `SetMessage`）；对话框经 `application.Get().Dialog.OpenFile()/SaveFile()`。
- Chrome headless 截图默认白底；图标类渲染必须加 `--default-background-color=00000000`，且透明度要用像素级 Alpha 检查验证（PowerShell System.Drawing）。
- GUI 自动化验证（computer-use）时：WebView2 的 AX 树混有其他 Chromium 窗口的噪声元素，但 Web 内容元素可命中（用元素目标点击）；全屏像素帧常报 stale，坐标点击基本不可用；CodeMirror 不接受 AXSetValue，要先 `Tab` 键聚焦再 `type`；原生文件对话框是可靠路径（对话框 AX 树完整）。2026-12 复测补充：数据网格打开时 AX 树被行/单元格占满（约 400 个元素封顶），左侧对象树按钮与标签元素会被裁掉——窗口截图帧标着 `actionable: true` 时，按该截图坐标点标签栏可用，对象树操作改走最近列表 / Ctrl+T；`getAXState({emit:false})` 后用 `elements()` 按 `title` 过滤定位比正则解析树文本稳。再次补充：网格单元格显示为 `row` 元素（title 是单元格文本），**双击进入编辑要用元素目标 `click(index, {clickCount: 2})`——按坐标双击不触发 onDoubleClick**；编辑器挂载的判据是 AX 树里出现 `NULL`/`✓`/`✕` 按钮和一个聚焦的 textfield，截图常是 stale 帧（`snapshot_mode: no_change`）不能当依据；CodeMirror 是先点编辑区再 `typeText`。P3 冒烟再补充（2026-12）：**刚绑定窗口就发未绑定的键盘输入（`pressKey`/`typeText`）会报 `independent_surface_requires_association`（不可重试，`action_sent=false`），先做坐标点击也照样被拒**；实测可行的做法是先发一次带目标的低层调用 `agent.computerUse.computer.type({text, target:{type:"coordinate",x,y}, app_ref})` + `computer.key({text:"Return", target, app_ref})`（这一次可能不落字），之后同一窗口上的 `typeText`/`pressKey` 就能送达——关联规则文档里没写，机制未查证，别据此推断别的路径。坐标点击在标着 `actionable: true` 的帧上可用。原生 `<select>` 的选项不在主窗口的 AX 树里（下拉是独立弹窗），`AXExpand` 也不会把选项行加进来：点一下 combobox 聚焦后用 `Up`/`Down` 改值（闭合的 select 在 Windows 上直接触发 change）。网格打开时连接 Tab 条、`+`、弹窗里的按钮都会被裁掉，只能按截图坐标点（连接 Tab 条在窗口顶部 y≈89，标签上的 × 在标签右侧）；先把网格行数减少（过滤）能让整棵树装得下。`elements()` 的结果先 `filter(Boolean)` 再用；原生文件对话框是独立表面，物理输入被拒，但 a11y 可用（`setValue` 填"文件名"文本框后点"保存/打开"按钮）。
- 工具沙箱下用 PowerShell `Start-Process` 启动的 exe 可能不写真实 `%APPDATA%`（写入被重定向），冒烟验证日志横幅时直接前台运行 exe（`./bin/redsqlite.exe &`）更可靠。想不碰真实 `%APPDATA%` 做冒烟：给进程设 `APPDATA=<临时目录>`（WebView2 用户数据目录随之落在 `%APPDATA%\<exe 名>\`）；用 `cmd //c start "" <exe>` 启动不继承 std 句柄，可复现正式包无控制台的日志场景。本机 wails3 CLI 与库版本不一致时不要跑 `wails3 task build`，手工构建等价于：`cd frontend && npm run build`，再 `go build -tags production -trimpath -buildvcs=false -ldflags "-w -s -H windowsgui" -o <临时目录>/x.exe .`（vite 的 `wails("./bindings")` 插件只给类型化事件接线，不会调用 CLI 重新生成 bindings）。
- 生成的 bindings 目录 `frontend/bindings` 依赖 vite 插件 `wails("./bindings")`；dev/build 会自动再生成。
- `build/windows/info.json`：语言键必须是 `"0409"`（模板默认 `"0000"` 会导致 Windows 完全读不到版本资源）；`fixed` 里 `file_version` 与 `product_version` 都要写四段式（缺 `product_version` 时 ProductVersionRaw 为 0 且属性页字符串为空）。
- NSIS（makensis）装在 `C:\Program Files (x86)\NSIS`，winget 安装后当前 shell 的 PATH 不会刷新，跑 `wails3 task package` 前需手动把该目录加进 PATH。
- **NSIS 安装器元数据**：安装器标题/安装目录/快捷方式/卸载项来自 `wails_tools.nsh` 的 `INFO_PRODUCTNAME` 等定义，模板默认值是 "My Product"/"My Company"（`build/config.yml` 的 `info` 段也是模板默认）——真实值在 `project.nsi` 里 `!include "wails_tools.nsh"` 之前显式 `!define` 覆盖（V3.1 修复"Product Setup"问题）；安装目录用 `$PROGRAMFILES64\${INFO_PRODUCTNAME}`（不含公司名层）。**`project.nsi` 必须带 UTF-8 BOM**：makensis 对无 BOM 文件按本地 ANSI 代码页解析，中文注释/© 字符会报 "Bad text encoding" 直接失败。
- Git Bash 的 `$'...'` 无法传递 NUL 字节（字符串在 NUL 处截断），用它 grep 二进制里的 UTF-16 字符串会得到假结果；验证二进制内容用 PowerShell 的 `[Text.Encoding]::Unicode`。
- **excelize 实测坑**（V2.5）：自己写文件时 `GetSheetDimension` 不刷新（Sheets 返回的行数只是信息性参考，真实 Excel 文件才准）；`GetCellType` 对数值单元格返回 `CellTypeUnset`（OOXML 数值无 t 属性，别拿它断言数字）；StreamWriter 写的字符串是 `t="inlineStr"` 不是 sharedString。导入按原始值读：日期是 Excel 序列数（与 CSV 一致按 TEXT 绑定，数值亲和列自动转换）。**`Rows.Columns()` 必须传 `excelize.Options{RawCellValue: true}`**：不传时返回的是"显示值"（千分位/日期/百分比等数字格式的结果，如 `1,234.50`、`12.34%`），数值还会按 15 位有效数字重排。`SaveAs` 按文件扩展名选格式：临时文件名丢了扩展名（如 `xxx.tmp`）会报 unsupported workbook file format——导出的临时文件名必须保留原扩展名。
- **在未关闭的 `rows` 循环里再发任何查询同样挂死**（单连接，同上一条死锁）：`ForeignKeysReferencing` 曾在 `foreign_key_list` 的循环里发 `PRAGMA table_info`，go test 无输出一直卡到超时。循环里要用的元数据先查完再进循环；`go test` 一律带 `-timeout`。
- `ALTER TABLE … DROP COLUMN` 不检查"被其他表的外键引用"；`foreign_key_list` 里隐式引用（未写明被引用列，`to` 为 NULL）与表名只是 ASCII 大小写不同的引用，直接按列名精确匹配会漏掉——删列预检要把 `to` 为空的情况按"引用主键"处理并用 `EqualFold` 比较（见 `ForeignKeysReferencing`）。`index_list.origin` 区分 `c`（CREATE INDEX）与 `u`（UNIQUE 约束自动创建）：后者不能单独删除，提示要指向"去掉约束"。
- 父表缺失的库在外键关闭时照常接受写入，但之后的 DML 会报 `no such table: main.<父表>`（即使语句与那个外键无关）——所以跨连接传输在父表未传输时直接阻断带数据的复制，而不是只给警告。
- 表重建/跨连接传输期间外键检查关闭，这个窗口只存在于进度弹窗/向导阻塞其余操作期间（排队中的读请求只读不写，不受影响）；改用 `PRAGMA defer_foreign_keys` 会把提交前校验重新扩大到全库，与"只查重建表及引用它的表"冲突，所以保留现状。
- **日志的 `io.MultiWriter` 遇到第一个 writer 写失败就返回**：`-H windowsgui` 的正式包双击启动时没有控制台，stdout 句柄无效，裸 stdout 排在前面会让日志文件**一行都写不进去**——控制台输出必须包成 bestEffortWriter（见 `logging.newSink`）；开发模式有控制台，所以这个 bug 只在正式包出现。
- **gofmt 会改写 doc comment 里的连续两个反引号**（转成弯引号）：函数/类型上方的注释里别写连续反引号，否则 `gofmt -l` 一直不干净。
- modernc 驱动把**空长度 BLOB** 扫描成 nil []byte，与 NULL 无法区分——取整列 BLOB 时要附带 `(col IS NULL)` 辅助列判别（见 `GetCellBlob`）。
- XLSX 单表上限 1,048,576 行：导出超限给明确错误提示改用 CSV/JSON；XLSX 导入跳过全空行（Excel 尾部常见样式空行）、短行补空单元格（各行列宽不齐是常态，与 CSV 的严格列数检查不同）。
- **单连接死锁（V3.0 实测）**：`SetMaxOpenConns(1)` 下，事务（BeginTx 后未 Commit）持有唯一连接期间，同库**任何**其他查询都会永久阻塞——测试里 `db.Query` 的 rows 不 Close、跨连接传输在源=目标时边开事务边读源，都因此挂死（go test 表现为无输出卡住）。测试中的 rows 必须及时 Close；引擎一律"读一批→关闭→写一批"。
- **SQLite CREATE TRIGGER 不校验 body 引用的表/列**（创建成功，DML 触发时才报 no such table）——删除/修改视图与触发器的引用检查只能做文本扫描（`ContainsIdentifier`）给警告，无法依赖 SQLite 阻断。
- **row-value 比较 `(a,b) > (?,?)` 对 NULL 不成立**（结果 NULL，行被丢弃）——排序浏览的复合游标分页对"可空且实际存在 NULL"的排序列必须回退 OFFSET（`SELECT 1 ... WHERE col IS NULL LIMIT 1` 探测，见 `sortColumnHasNulls`）。
- **Wails 事件（V3.0 实测）**：Go 侧 `application.Get().Event.Emit(name, data)`、前端 `@wailsio/runtime` 的 `Events.On(name, cb)`（回调里 `ev.data`）；单测环境 `application.Get()` 返回 nil，发事件前必须判空。字符串比较的亲和性转换在 row-value 内逐对生效，字符串参数绑定到数值列会自动转数字。
- **bindings 生成器把 Go string 枚举生成 TS enum**（如 `FilterOp` → `FilterOp.FilterEq = "eq"`）：TS 里给枚举类型字段赋值必须用枚举成员，字符串字面量不兼容（编译报错）。
- **驱动错误消息的真实形状（探针实测，modernc v1.44）**：服务层包装后是「`中文前缀: ` + 驱动消息」，驱动消息 = `[分类前缀: ] SQLite 英文消息 [ (扩展结果码)[ (SQLITE_XXX)]]`——分类前缀只有 `SQL logic error` / `constraint failed` 两种且**可缺省**（`database is locked (5) (SQLITE_BUSY)`、`attempt to write a readonly database (8)`、`datatype mismatch (20)` 都没有），扩展码是数字（275 = CHECK、787 = 外键、1299 = NOT NULL、1555 = 主键、1811 = 触发器 `RAISE`、2067 = UNIQUE）。多语句执行的逐条错误不带服务层前缀。写正则前先用探针采一遍真实消息，别凭印象。`error in view/trigger X: …` 的内层还是一条驱动消息。
- **SQL 页的事务控制语句（探针实测，SQLite 3.51）**：单条 `BEGIN` 成功后连接停在事务里（见不变量 21）；冲突时回滚的合法写法只有 `INSERT OR ROLLBACK INTO …` 与 `UPDATE OR ROLLBACK …`——`DELETE OR ROLLBACK`、`REPLACE OR ROLLBACK`、旧式的 `ON CONFLICT ROLLBACK` 都是语法错误；`OR ROLLBACK` 冲突时报错原文与普通约束冲突完全相同，事务却已被回滚；`ROLLBACK TO` 不结束事务；不在事务里时 `SAVEPOINT` 会开启一个，RELEASE 最外层保存点等于提交。
- **Wails 文件拖放（beta.12 实测）**：`EnableFileDrop: true` 只是放行，前端根节点必须带 `data-file-drop-target`（运行时按指针下的元素 `closest('[data-file-drop-target]')` 找目标，找不到就静默丢弃）；npm 包里的 `@wailsio/runtime` 不会执行 `frontend/public/wails/custom.js`（它用 HEAD 请求探测 `/wails/custom.js`，在本应用里加载不到）——要注入脚本只能在构建后的 `index.html` 里内联（冒烟用），正式代码别依赖这条路。单实例的 `OnSecondInstanceLaunch` 里拿到的是完整的 `os.Args`（含程序名）与第二个进程的工作目录，相对路径要按它解析。
- **CodeMirror 抢占 Ctrl+Enter**：它的默认键位把 Ctrl+Enter 绑成"插入空行"，在编辑器内先于冒泡到 window 的监听生效——SQL 页的快捷键监听必须挂在 window 的**捕获阶段**并 `stopPropagation`，否则先多出一个空行再执行。
- **zustand 的 `set` 返回新数组就会通知订阅者**：状态没变的写法要原样返回 `s`（或先判断再 `map`），否则 `Object.is` 比较失败、组件白白重渲染（`setInTransaction` 的写法）。
- **`foreign_key_list` 的 id 不按书写顺序**：列级外键与表级外键混写时编号由解析顺序决定，前端只能按 id 聚合、不能按行号猜。
- **NSIS 脚本里的引号**：`!define` 的值含引号时用反引号字符串 + `$\"`，单引号的 `$"…$"` 会被当成未知变量（warning 6000）；`wails_tools.nsh` 是生成文件不要改；`build/config.yml` 的 `fileAssociations` 不要填——运行 `wails3 task common:update:build-assets` 会用模板覆盖手工维护的 `project.nsi` / `info.json` / manifest。
- **PowerShell 5.1 读无 BOM 的 UTF-8 脚本按 ANSI 解析**：中文注释被错误解码时可能把换行一起吞掉，下一行代码变成注释的一部分（表现为"变量为空"却看不出原因）——`.ps1` 里只写 ASCII，或存成带 BOM 的 UTF-8。
- **computer-use 冒烟的补充（2026-12）**：a11y 的元素点击**不会移动焦点**——`typeText` / `pressKey` 落不到输入框与 CodeMirror 里，先按截图坐标点一下目标再敲键；"关闭"按钮按 title 找会先命中**窗口标题栏的 ×（index 2）**，一点应用就退出了，要限定范围或用 aria-label（如"关闭 a.db"）；`left_click_drag` 产生不了真实的 OLE 拖放，系统级拖放只能手动验证；网格行多时整棵树被裁到 400 个元素，先用快速过滤把行数降下来再找对象树。

## 测试要求

- 改 Go 后端：跑全部 `go test`（repository 集成测试会建真实临时 SQLite 文件，覆盖分页/编辑/删除/查询/只读判定/多连接并存与同路径复用；services 覆盖结构编辑预览的阻断与提示）。services 测试里需要 `appdata.Store` 的一律经 `newQueryFixture`/`newTestAppData`（`t.Setenv` 把 APPDATA 重定向到临时目录），不得读写真实的 `%APPDATA%`。`go test` 带 `-timeout`：单连接死锁表现为无输出卡住。
- 改前端：`npx tsc --noEmit` 必须零错误（strict + noUnusedLocals）；`npx vitest run` 跑纯逻辑单测（utils、Zustand store——`connectionsStore` 用 `vi.mock("../api")` 替换绑定层、`TabPanes` 等用 `react-dom/server` 渲染的展示组件）。项目没有 DOM 测试环境（jsdom/testing-library），effect 类逻辑靠手工/自动化冒烟验证。
- 发布/交付前：`wails3 task build` 成功 + 手动冒烟（打开库 → 浏览表 → 结构编辑一次 → 执行 SQL → 开第二个库验证 Tab 切换 → 切浅色主题目检对比度）。

## 路线图状态（V3 已完成，2026-08）

已完成迭代：

- **V1.1 可分发 + 大表性能**：NSIS 安装包（`wails3 task package`）、版本号单一来源（Taskfile `APP_VERSION`）、slog 落盘日志 + 启动版本横幅、行数统计异步化（翻页不再 `COUNT(*)`）、默认顺序 rowid/主键游标分页（排序仍 OFFSET，见不变量 8）。
- **V1.2 编辑体验与 SQL 增强**：多语句执行（事务 + 逐条结果 + 失败整体回滚 + 逐条危险确认）、CSV 导入向导（选文件 → 预览 50 行 → 列映射 → 事务插入，失败回滚）、查询中止反馈（计时器、区分中止/超时、执行中编辑器只读）、SQL 格式化（`utils/sqlFormat.ts`）。
- **V2.0 表结构可视化编辑**：`internal/schemadsl` 生成 ALTER/CREATE TABLE（加列/改列名/删列/改表名/删表 + 新建表设计器），SQL 预览弹窗（阻断原因/警告），预检主键/索引覆盖/外键引用/同名冲突；触发器分组显示 + 触发器/索引 DDL 查看与删除；结构页右键菜单；Tab 随表重命名/删除联动。
- **V2.1 多数据库 Tab**：Store 连接注册表（每连接单 *sql.DB + 独立取消；同路径复用防自锁）、全部服务 connID 化、前端 connectionsStore + 数据库连接 Tab 条、关闭连接联动清理 Tab、DatabaseInfo 增加 connId/reused。
- **V2.2 主题与分发**：主题切换（跟随系统/浅色/深色，CodeMirror 联动）、以只读方式打开（显式勾选）、`wails3 task build:arm64` Windows ARM64 交叉构建。
- **V2.3 设计器补全**：新建表支持外键（表级 FOREIGN KEY + 动作白名单）与生成列（VIRTUAL/STORED）；索引可视化创建（自动命名/同列重复警告，结构页与对象树入口）；结构页外键区块；SQL 编辑器接入真实表/列名补全（GetCompletionSchema，随结构刷新重载）；NSIS 安装包在 V2 代码下重新打包验证。
- **V2.4 表重建引擎**：`services/redesign.go` 实现"建新表→拷数据→删旧改名→重建索引/触发器"的单事务重建（提交前全库 foreign_key_check，失败整体回滚）；支持改类型/NOT NULL/默认值/列序/主键/表名/删列/新增列回填默认值/新增外键；保守阻断（CHECK/列级 COLLATE/生成列/复合外键/部分与表达式索引涉改动/被引用表重命名）；RedesignModal 列网格 + 上下移排序 + 多语句 SQL 预览。
- **V2.5 数据链路增强**：Excel(.xlsx) 导入（`internal/tabular` 共享事务引擎 + `internal/xlsximport`，向导选工作表/预览/列映射）；Excel 导出（excelize 流式写入保留类型，超行上限明确报错）；数据库在线备份（VACUUM INTO，目标不可覆盖，只读连接可用）；BLOB 单元格增强（完整内容在线查看、图片魔数预览、另存为/从文件替换，FileService 经 Base64 传输）；表数据页复制行（单列 INTEGER 主键自动取新自增值，约束冲突整体回滚）。
- **V3.0 跨库传输 / 视图设计器 / 筛选构建器 / 债务清理**：>2^53 大整数 bigint 标记编码（cell 包 + 前端类型/编辑/游标全链路）；视图设计器（Preview/ApplyCreateView、AlterView=DROP+CREATE 单事务、DropView，ViewDesignerModal + SchemaTree 视图区右键 + Tab 联动）；列筛选构建器（`domain.FilterCondition` 操作符白名单，后端 WHERE 构造，与游标/排序/快速过滤组合）；排序浏览的复合游标分页（排序列+游标列 row-value 比较，NULL 排序列回退 OFFSET）；表重建支持复合外键（(id,seq) 聚合原文重建，涉删改名列阻断）；大表重建按 rowid 分块拷贝 + `redesign:progress` 进度事件；跨连接传输 TransferService（预检冲突/依赖提示，目标单事务分批写入 + `transfer:progress`，同连接拒绝防死锁，TransferWizard 向导 + 表右键入口）。
- **V3.1 打开数据库子窗口**：连接 Tab 条的「+」先弹出打开数据库弹窗（`OpenDatabaseModal`）——最近打开列表优先、浏览文件兜底，只读开关对两种方式同时生效，本次会话里已打开的库标记「已打开」、点击即切换过去。
- **审计修复（2026-12）**：建表与表重建不再丢失单列非 INTEGER 主键、默认值与主键列的 NOT NULL；SQL 页可直接创建带 BEGIN…END 体的触发器；正式包日志恢复落盘；表重建保留索引的 COLLATE/DESC 与 STRICT、支持被视图引用的表、拒绝虚拟表；Excel 导入读原始值；危险检测与语句分类覆盖 CTE 写入和 `REPLACE INTO`；Tab 常驻保活（不变量 15）。
- **审计修复第二批（2026-12）**：TEXT 列输入不再被强转成数字（`utils/cellInput.ts`）；BLOB 单元格双击打开查看器而不是行内编辑；`INSERT … RETURNING` 展示返回行与写入行数，导出入口拒绝重放；开启 WAL 时只读库可正常打开；表重建的外键校验收窄到"重建表 + 引用它的表"并在预览期阻断被引用列的改名/删除，隐式 rowid 原样保留；表名/列名含白名单以外字符的库对象可正常浏览、编辑、重建（`identifier.QuoteExisting`）；跨连接传输改表名时连带触发器可成功（词法扫描改写 ON 子句）；被取代的浏览请求/行数统计立即中断（`DataService` 取消登记）。
- **审计修复第三批（2026-12，P3 + 加固）**：导出——浮点数不再输出成科学计数法、CSV 默认防范公式注入（设置可关）、XLSX 超长单元格截断并提示、Inf/NaN 以字符串写出、临时文件 + 改名落盘（不变量 16）；跨连接传输——父表未传输时带数据传输阻断、改表名时自引用外键一并改写、完成后报告悬空引用数、名字冲突判断忽略大小写；视图设计器支持非 ASCII 裸名字并给出明确的解析失败错误；表重建阻断 ON CONFLICT/DEFERRABLE，并修复"旧列全被替换"时的默认值回填；删列预检区分约束索引与普通索引、识别隐式外键引用；行定位键由后端校验；配置原子写入 + 损坏隔离 + 日志遮蔽字面量；设置数字输入不再边打边纠正、每页行数下拉保留非预设值、只读连接右键菜单置灰写操作、导入向导只拦"NOT NULL 且无默认值"的未映射字段、翻页复用行数统计；修复打开/切换/关闭连接后内容区显示别的连接的 Tab（不变量 9）。
- **体验优化批次（2026-12，审计报告的 11 条建议，随 v1.2.0 发布）**：SQL 页有选区执行选区、否则执行光标所在语句，报错的词映射回编辑器（不变量 5）；长任务统一登记、全局清单可中止，导出在 WAL/只读库上不占主连接（17）；导入向导支持导入到新表、编码选择（自动识别 GBK）与分隔符覆盖（18）；网格键盘导航、多行 textarea 编辑、新增行可显式填 INTEGER 主键（22）；对象树搜索、展开看列、影子表折叠为只读（22）；打开方式——新建空库、命令行参数与文件关联（安装器注册到"打开方式"，不抢占默认程序）、单实例、拖放（19）；单元格查看器——长文本全文查看/编辑/另存、JSON 美化、十六进制（12）；表重建展示将重建的索引/触发器 DDL、可删除现有外键、关闭前脏检查，传输向导展示目标侧 DDL（7、13）；错误 Toast 常驻可复制、提醒单独一档、约 60 种 SQLite 报错中文化（原文保留）、行号显示绝对序号、被占用的库不再误报"可能已损坏"（20）；会话恢复——启动时重开上次的库并找回 SQL 页签草稿，设置可关（19）；手动事务可见化——SQL 页 `BEGIN` 之后连接标签有标记、状态行有提交/回滚，关闭前确认（21）；安装器简体中文 + 模板残留清理（`config.yml`、各平台 manifest/plist、`package.json`）。冒烟中顺带修掉：树节点展开后卡在"加载字段中…"、单条 `BEGIN` 的危险确认理由词不达意。
- **公开发布记录**：v1.0.0（2026-08-29，tag + GitHub Release，产物 `RedSQLite-windows-amd64-installer.exe` / `RedSQLite-windows-amd64.exe`）；v1.1.0（提交 1aef230，未打 tag、未发 Release）；v1.2.0（2026-12-07，= 审计修复三批 + 体验优化批次，tag `v1.2.0` + GitHub Release，产物沿用 v1.0.0 的命名并新增 `RedSQLite-windows-arm64.exe` 便携版与 `SHA256SUMS.txt`）。README/AGENTS 里的 "V3.x" 是内部迭代名，对外版本号以 `Taskfile.yml` 的 `APP_VERSION` 为准。

下一步候选（按优先级，勿跳级实现非目标项）：

- P3：EXPLAIN 查询计划展示、运行 SQL 文件 / 转储 SQL 文件（V3.0 未纳入）、排序游标分页对 NULL 列的支持（IS NULL 感知的 seek 谓词）
- 测试补强：前端组件测试、损坏数据库/锁定数据库场景、干净 Win11 虚拟机安装包验收（V1.1 遗留的手工项）、ARM64 真机验收
- 已知限制：排序浏览对含 NULL 的排序列/视图/复合主键仍走 OFFSET；同一路径以不同模式二次打开时沿用首次模式；表重建不支持含 CHECK/列级 COLLATE/生成列/ON CONFLICT/DEFERRABLE 的表、主键带 DESC 的表与虚拟表（均明确阻断），复合外键涉删改名列、依赖视图引用了被删改的列时阻断；表重建/传输期间外键检查短暂关闭（见已知坑）；跨连接传输不保留 rowid/自增计数、不支持覆盖目标同名表；Excel 导入日期按序列数处理（不做格式化解析）、.xls 旧格式不支持；BLOB 在线查看/文件传输上限 32MB；筛选后的行数统计进行中连续翻页时，统计会被取数请求打断并重新发起；会话恢复只恢复 SQL 页签（表数据页/结构页不恢复），关掉恢复后再启动会把上次的现场覆盖成当前状态；手动事务的状态是推算的（不变量 21 的已知偏差）；系统级拖放、安装器与文件关联、第二个实例唤醒前台窗口这三项只在应用侧验证过，真机/干净虚拟机验收未做；中文化只覆盖已采集到真实格式的报错，没见过的仍显示英文原文
- 分发待办：干净虚拟机安装验证、可选代码签名（`wails3 task sign:installer`，需证书）

## 参考

- 原始开发文档（V1 规划，定义了目标/非目标/阶段划分，用户会话中提供）
- Wails v3 文档：https://v3.wails.io/（beta API 变化快，以当前安装版本源码 `pkg/application` 为准）
