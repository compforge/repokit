# Repository 浏览与布局设计

`repocli view` 是帮助 reader 理解当前 Repository 的本地浏览工具。读者先通过 Component
理解项目如何组织，再通过 graph 找到值得阅读的节点、沿关系阅读源码，通过 diagnostics
判断当前分析有哪些缺口。布局围绕这三个阅读任务组织。

本文汇总当前布局、交互与设计理由，是 viewer 的统一设计说明。

```sh
repocli view
repocli view --repo /path/to/repo --addr 127.0.0.1:5484
repocli view --level O0
repocli view --level O2 --workers 2 --timeout 3m
```

命令打印浏览器 URL，Ctrl+C 退出。地址限于 loopback；端口设为 0 时自动分配。
`--timeout` 限制每次捕获和构图，不限制浏览会话时长。网页模式不接受 `--json`。

## 组件范围

`repocli view --component api --component lib` 在同一张图中分析多个组件，保留所选组件之间的依赖。
参数是相对仓库的组件根目录，可重复或用逗号分隔。重复值合并，未知根目录报错。
按完整仓库布局中最具体的归属选材。选择 `.` 只包含根组件，独立的嵌套组件需要另选。
省略参数时分析全仓，包括没有归属的材料。

组件筛选发生在文档预算和 CodeGraph 解析之前。选中组件的清单和共享 TypeScript 声明摘要可参与分析。
捕获身份和第三方声明发现仍使用完整工作树上下文。`data.analysis.components` 记录选择范围。
未选择组件的源码不参与解析，图中的依赖仅能解释所选范围。

## 分析深度与覆盖范围

网页、刷新和一次性诊断使用同一分析级别。`--level` 可以取以下三个值。

| 级别 | 用途 | 阅读结果时的边界 |
|---|---|---|
| O0 | 快速查看声明和目录结构 | 未解析源码依赖，不能从空的调用列表推断没有调用 |
| O1（默认） | 阅读跨文件的符号关系 | 只保留解释依赖所需的局部绑定。普通局部初始化中的调用归到所属函数，文件内部的使用位置可能不完整 |
| O2 | 查看全部支持的使用位置和依赖 | 运行期目标仍可能未知，分析通常需要更多时间和内存 |

`--workers` 限制并行提取文档的数量。默认按可用并行度选择，最多 4 个。设为 1 可串行提取，后续全图分析仍会使用内存。
预算耗尽时本次构图失败。可以显式改用较低级别，或用 `--max-documents` 缩小材料范围。刷新失败保留上一次成功的快照。

Viewer 用 CodeGraph 的原生视图读取符号、文档和目录。各层复用同一组发布表和证据，不受 Cypher 查询结果行数限制。

## 使用 TypeScript 第三方声明

网页和一次性诊断默认使用同一套输入，优先级为 `--typescript-environment FILE`、
仓内 `.codegraph/typescript.json`、自动发现。`--typescript-environment off` 关闭自动发现，保留仓内摘要。

自动发现复用同一份快照的 Repository 布局。RepoKit 汇总共享一个 Depot 依赖目录的 Component
在 `package.json` 声明的直接依赖，跳过仓内包和 `workspace:` 引用。每个包先从该目录的
`node_modules` 安装内容读取。缺包时，若 `bun.lock` 有顶层精确版本，可读取本机 Bun 缓存中
名称和版本都匹配的包。只提供包清单和类型声明，不联网、不安装依赖、不执行项目代码。

Component 根目录 `tsconfig.json` 的 `compilerOptions.types` 指定全局类型，未指定时使用直接依赖的
`@types/*`。全局类型额外跟踪其声明依赖。同一依赖目录只扫描一次，各组件按自己的配置选择全局类型。
仅由 Makefile 划分的子组件按最近的 `package.json` 选择依赖目录。
独立的 `node_modules` 可以提供同名包的不同版本，按目录路径排序加载。一次刷新合计最多扫描
10 万个目录项、1 万个输入文件和 64 MiB。超出预算时丢弃当前目录的不完整声明，保留已加载的其他目录。
存在嵌套版本覆盖、特殊模块映射或需要完整名称绑定时，建议提供显式环境文件。

Refresh 重新解析依赖，只在本次进程内复用文件身份、大小和修改时间均未变的材料。
Diagnostics 页面和 `view --diagnostics` 报告展示依赖目录、包数、Bun 缓存来源和文件复用量，
或跳过原因。JSON 中的 `data.typeScript` 是按依赖目录排列的数组。快照标识只覆盖仓库材料。

如需显式提供环境，先用匹配依赖版本的
[CodeGraph 声明生成器](https://github.com/compforge/codegraph/blob/main/docs/frontend/typescript.md#声明环境)
选择目标项目实际引用的包。从项目根运行以下命令，其中 `CODEGRAPH` 指向已执行
`make setup-typescript-corpus` 的 CodeGraph 源码目录。

```sh
envfile=$(mktemp)
node "$CODEGRAPH/semantics/typescript/declarations.mjs" --environment \
  --project ./tsconfig.json --node-modules ./node_modules > "$envfile"
repocli view --diagnostics --typescript-environment "$envfile"
repocli view --typescript-environment "$envfile"
```

生成器支持重复指定 `--project`。请让同一组项目使用相同的全局类型环境。
生成文件包含依赖的声明内容，应放在仓库外。路径相对命令的工作目录解析，文件上限 128 MiB。
每次构图和 Refresh 重新读取该文件，依赖变更后需先更新文件。
使用显式文件时不会再自动读取安装目录。

显式环境优先于仓内的[声明摘要](codegraph.md#typescript-声明环境)。已证明来自第三方的成员不会产生仓内依赖边。
未知接收者仍会产生诊断。快照标识只覆盖仓库材料，比较结果时需同时记录声明环境。

## 一次性诊断报告

```sh
repocli view --diagnostics
repocli view --diagnostics --category unknown --limit 10
repocli view --diagnostics --category environment --code unresolved_import --limit 10
repocli view --diagnostics --code unresolved_import_binding --limit 0 --json
```

`--diagnostics` 复用网页的工作树捕获、选材、预算和构图入口，输出报告后退出，不监听端口。
可用 `--repo`、`--max-documents` 和 `--timeout` 指定范围和预算，不能同时指定 `--addr`。

默认展示前 5 条图诊断或未解析绑定。显式指定筛选条件时，分析边界也参与匹配。用 `--code` 精确选择诊断码，用 `--category` 选择
`internal`、`external`、`environment`、`dynamic`、`unsupported` 或 `unknown`。两个条件同时提供时取交集。
用 `--limit 0` 展示全部匹配项。筛选与截取只影响明细，采集缺口与全图统计始终保留。
构图成功时诊断数量不影响退出码。

JSON 使用[统一结果](cli-output.md)。`data.snapshot` 提供快照标识、捕获完整性和采集缺口。
`data.documents` 是选入图的文档数，`documentPairs` 和 `directoryPairs` 统计两层直接依赖，
`crossFileCalls` 按调用位置与目标声明的路径不同统计 calls 边。
`data.analysis` 记录 `level`、选材后的候选数量 `candidates` 和文档上限 `maxDocuments`。
比较结果时先核对快照、级别和文档覆盖，再查看 `counts` 中的 `document_limit`、`document_byte_limit` 和 `source_unavailable`。
候选数在读取内容前统计，读入后识别为二进制或非 UTF-8 的材料也可能被排除。

`data.coverage` 给出当前批次的图诊断数 `diagnostics`、未解析绑定数 `missed` 和分析边界记录数 `analysis`。
View 一次分析选入的文档，候选范围和上限见 `data.analysis`。[调用查询](code.md#从声明查调用方)另有按目标统计的覆盖范围。

`counts`、`reasons` 和 `categories` 分别按诊断码、诊断码下的原因和分类统计三个通道的记录，均不含快照采集缺口。
`dynamicCalls` 统计所有 `code=dynamic_call` 的记录，包含其他分类下的调用。
`matched` 是截取前的匹配数。`data.diagnostics` 保存样本及其位置，`channel` 标明 `diagnostic`、`missed` 或 `analysis`。
顶层 warning 仅对应采集缺口和选中的图诊断。

每条明细的 `category`
由 CodeGraph 按现有证据判定。查看 `reason` 和 `importFailure` 可区分接收者未知、模块未加载和转导出等情况。
例如 `dynamic_call` 可能源于未知接收者，使用 `--category unknown` 会显示这样的调用。
`internal` 为零仍可能存在尚未定位到仓内的漏绑。声明材料见 [TypeScript 声明环境](codegraph.md#typescript-声明环境)。

## 模型与流程

```text
工作区 → 捕获一次工作树 → 选定组件与文档
                       ├─ 组件布局 → Component 首屏
                       └─ 后台构图 → 发布只读快照 → 按需读取图、证据、诊断和源码
```

命令在确认组件范围后打印地址。网页先展示组件列表，图和诊断在分析完成后开放。
构图失败时页面保留组件列表和失败原因，可通过 Refresh snapshot 重试。
选材、分析级别和预算仍作用于整个请求。切换图层只改变返回给浏览器的内容。
一次性 `--diagnostics` 仍会等待构图结束。

Viewer 在 `GraphSnapshot.Graph` 中保存 CodeGraph 的只读 `GraphFacts`，分析报告单独保存一份。
Go 调用方通过 `snapshot.Graph.View()`、`Symbols()`、`Documents()` 和 `Directories()` 读取数据。
`Within` 保留范围内的孤立节点和两端都在范围内的边。Component 归属与清单依赖由 RepoKit 解释。
HTTP 接口按层逐条编码节点与关系。为保证顺序，遍历时仍需暂存匹配的键。
Document 和 Directory 的 `depends_on` 保存端点、置信度和原始关系 ID。
选中聚合边后点击 View source evidence，服务端按 ID 取回原始关系和端点。源码从同一快照读取。
按层浏览不会为每一层复制整张图，选择 All facts 时仍需传输所有节点与关系。

## 页面布局

页面提供三个独立 tab，共用同一份快照。首次打开进入 Component；切换 tab 保留当前图的位置与详情。
仓库身份、当前视图的统计、Refresh snapshot 和快照标识位于公共区域，帮助读者确认正在阅读哪个仓库、哪个版本。

| Tab | 回答的问题 | 主要布局 | 设计思路 |
|---|---|---|---|
| Component | 项目由哪些部分组成，它们如何嵌套？ | 按组件根目录组织的树与信息卡片 | 先建立项目组织结构，再进入代码细节 |
| graph | 哪些节点值得读，它们如何协作？ | 左侧阅读入口、中间图与顶部工具栏、右侧详情 | 从整体关系进入局部，再用源码和证据验证理解 |
| diagnostics | 哪些材料或关系没有被完整分析？ | 独立搜索框与诊断列表 | 集中解释图的缺口，让读者能判断结论的边界 |

### Component：组件嵌套树

Component 按最近父组件的根目录包含关系嵌套，缩进与连线表达层级。一个组件下可以包含多个子组件；
没有父组件的条目并列展示。根目录 `.` 显示为 Repository root。

每张卡片展示组件名称、语言、根目录、manifest、包工具及识别证据。目录归属决定这里的层级，
组件之间的调用或依赖由 graph 表达。将 Component 独立成页，可以先读项目布局，避免组件卡片与代码节点争夺画布。

### 选择观察层次

Repository 页展示组件布局。选择 Explore component dependencies 查看[组件依赖](repository.md#component-graph)，
也可以直接进入某个组件的目录范围。graph 页默认从 Components 开始，可选择 Components、Directories、Documents、Symbols 或 All facts。

- Components 使用组件根目录作为端点，区分源码、清单和构建三类证据。目录详情会标出仓库根和组件根，两个角色可以重合。
- Directories、Documents 使用同一快照的聚合依赖。选择边后可通过 View source evidence 回查原始操作。
- Symbols 展示声明关系。All facts 还可查看使用位置、绑定和跨层结构，并按选中的节点类别聚合。

从组件查看目录时，仅列出该组件拥有的目录。从目录查看文件时，范围覆盖其子树。从文件可直接查看其中的声明。
点击范围标签可回到全仓同层视图。切换层级使用同一份已发布的图。

### graph：围绕画布组织阅读流程

桌面布局如下；窄窗口下，详情区移动到图的下方，顶部工具栏允许换行。

```text
Repository identity                         Statistics / Refresh snapshot
Component | graph | diagnostics                         Snapshot identity

Explore          | Level / Layout / Search / Filters / Reset    | Details
Top 10 / Fit     | View title / Shape and color legends          | Node or edge
Ranked results   |                                              | Source
or search hits   |                 Graph canvas                 | Evidence
                 | Visible counts / Scope / Display limits      |
```

| 区域 | 当前内容与交互 | 设计思路 |
|---|---|---|
| 左侧 Explore | 无搜索词时列出 Top 10；有搜索词时列出匹配节点，附类别、邻居数、入向/出向计数及位置 | 为不熟悉项目的读者提供起点，也为已有目标的读者提供定位入口；侧栏 Top 10 不决定默认画布范围 |
| 顶部工具栏 | 观察层次、布局、名称/路径搜索、Node kinds、Relation kinds、最右侧 Reset；筛选以浮层展开 | 将影响图阅读范围的操作集中放在画布上方，给结果列表留出高度 |
| 中间画布 | 全局图、Top 10 或选中节点的一跳邻域；配合形状、颜色、线型和大小 | 先看关系结构，再逐步聚焦具体符号；各视觉通道表达不同信息 |
| 右侧 Details | 节点身份、所属 Component、源码、marker，或关系原始证据 | 图负责导航，详情负责解释，读者可沿证据核对图上的判断 |
| 画布底部 | 当前绘制数量、候选总数、范围说明和显示上限提示 | 明确当前看到的只是哪个范围，避免把未绘制误读为不存在 |

#### 全局图、Top 10 与局部邻域

**默认 graph 是当前筛选范围的全局视图。** 全局表示没有聚焦到某个节点的一跳邻域；具体范围仍由
node kinds、relation kinds、confidence 与材料选择共同决定，并受绘制预算限制。

Top 10 是独立的阅读视图。点击 Top 10 按钮进入，再次点击返回当前筛选范围的全局图。
侧栏无搜索词时持续提供 Top 10 阅读入口，画布可以同时保持全局视图。

| 操作 | 结果 |
|---|---|
| 单击画布节点 | 在详情区查看节点、源码与排名依据 |
| 双击画布节点，或点击搜索/排名结果 | 聚焦该节点的一跳邻域 |
| 点击详情中的 Explore this neighborhood | 聚焦该节点的一跳邻域 |
| 单击关系边 | 查看聚合关系包含的原始关系与证据 |
| Degree | 在全局图按最少语义邻居数筛选节点，拖动时保持节点位置、缩放和视野中心 |
| Zoom | 滚轮缩放，或用右下角的 − / + 围绕画布中心缩放。百分比显示当前倍率 |
| Fit graph | 调整缩放与居中，让当前可见的节点适应画布；筛选与视图模式保持原样 |
| Reset | 清空搜索、恢复 Auto 布局和默认筛选、关闭筛选浮层、清除节点详情并回到全局图；使用当前快照 |
| Refresh snapshot | 重新捕获工作区并构图，更新三个 tab 共用的数据 |

全局视图达到绘制预算时，优先展示中心性靠前的节点，并提示数量限制。Top 10 只绘制榜上节点之间
已有的关系；局部视图展示筛选范围内的一跳关系，达到上限时保留选中的节点。

#### 按连接度阅读全局图

在画布右下角调高 Degree，先看连接较多的节点，再逐步调低阈值，观察哪些节点与它们相连。
刻度取自当前图的实际连接度，低值区更细。滑块下方显示符合阈值的节点数与候选总数，画布底部显示实际绘制数量。
超过绘制上限时，优先保留连接度高的节点，以及两端连接度都高的边。

Degree 与 Top 10 使用相同的语义邻居计数，在应用类别、材料和置信度筛选之后、绘制截断之前计算。
例如某个节点有 20 个邻居，每个邻居只连接它。调到 ≥ 20 后，这个节点仍会保留。
双击它可以查看一跳邻域，点击 Back to graph 回到原阈值。Top 10 和一跳邻域独立于 Degree，
搜索仍覆盖全部候选节点。切换观察层次、范围或筛选条件时，Degree 归零。

#### 搜索与筛选

搜索在选中的 node kinds 内匹配名称与路径，更新左侧结果列表；选择结果后进入节点邻域。
输入搜索词本身不裁剪画布。筛选决定候选图，改变关系类型或 confidence 会重算中心性。

All facts 使用以下默认筛选。单独选择某个层次时，默认启用该层的节点和关系类别。

- Node kinds：Struct、Class、Interface；没有这些类型时选择 Function。
- Relation kinds：calls、reads、writes、uses_type、captures、uses_resource、extends、implements、overrides。
- Evidence：所有 confidence 等级。
- 材料范围：排除已标记的依赖、生成物、构建产物与测试夹具，以及 Go 测试文件和 test/tests/__tests__ 目录；可勾选包含这些材料。

筛选仍按具体 kind 选择。形状与颜色只是帮助识别的大类，不改变底层节点或关系类别。

#### 中心性：帮助选择阅读起点

当前按**不同语义邻接节点数**排序，可视为 degree centrality 的直接计数形式；入向与出向分别展示，
同一邻居在总数中只计一次，重复引用不会抬高排名。调用、引用、类型与模块等语义关系参与计分，
目录归属、声明、包含与 `binds_to` 导航边不参与。

方法、字段和引用通过 CodeGraph 已有的 membership/enclosure 归入选中的类型，形成可读的聚合关系。
类型级视图因此可以表达一个 struct 与哪些其他类型发生联系，而不必先展开其每个方法和每次引用。

节点大小表达连接程度，Top 10 给出可解释的阅读顺序。连接多也可能来自日志、工具或基础设施类型，
因此中心性只是结构上的阅读提示；业务核心仍需结合 Component、名称和源码判断。

#### 视觉编码：形状、颜色、线型与大小

节点用形状区分大类，保留大小来表达连接程度：

| 节点大类 | Node kinds | 形状 |
|---|---|---|
| 类型 | Struct、Class、Interface | 菱形 |
| 可调用单元 | Function、Method | 圆形 |
| 字段 | Field | 矩形 |
| 其他 | 未归入以上类别的 node kinds | 六边形 |

关系用颜色区分大类，边与箭头使用同一颜色；选中关系时仍保留类别颜色：

| 关系大类 | Relation kinds | 颜色 |
|---|---|---|
| 调用 | calls | 蓝 |
| 数据 | reads、writes、captures | 橙 |
| 资源 | uses_resource | 棕 |
| 绑定 | aliases、decorates、binds_to | 玫红 |
| 类型 | uses_type、extends、implements | 紫 |
| 模块 | imports、exports | 青绿 |
| 结构归属 | contains、encloses、declares、occurs_in、located_in、in_namespace | 玫红 |
| 其他 | 未归入以上类别的 relation kinds | 灰 |

线型独立表达静态证据强度：exact 用实线，constrained 和 speculative用虚线。
聚合边只要包含非 exact 关系就使用虚线，完整依据保留在详情中。颜色回答“是什么关系”，线型回答
“证据确定到什么程度”，两者可以同时读取。图上分别提供节点形状、关系颜色和线型图例。

#### 节点排布

Layout 默认选择 Auto。先用全局图判断联系密集的区域，再双击具体节点，查看它的一跳邻域。
手动选择的布局会保留到切换布局或 Reset。Fit graph 只调整缩放与居中。

| 观察范围 | Auto 布局 | 如何阅读 |
|---|---|---|
| 一跳邻域 | Radial | 关注节点居中，邻居围绕它排列。手动选择时以关注节点或排名首位的节点为中心，环按无向跳数排列，不可达节点在最外圈。 |
| Components 或只勾选 calls | Layered | 从每个入度为零的强连通分量中选一个起点，沿有向边按最短距离分层。宽层可以折行，依赖方向以箭头为准。 |
| Directories、Documents、Symbols | Grouped | 目录和文件按父目录分组，符号按声明文件分组。先排组内节点，再按组间关系用力导向布局排列各组。 |
| All facts | Force-directed | 有关联的节点互相吸引，互不连通的子图分开排布。 |

手动选择 Grid 可逐项查看节点。Grouped 只为包含多个可见成员的组画框。如果所有节点都属于同一组，
或没有可分组的节点，直接使用 Force-directed。分组框只用于排布，原始边仍指向实际节点。
切换布局保留筛选、排名和关系证据。缩小时优先显示少量组名或关键节点名，悬停可查看具体节点名。

画布最多显示 250 个节点和 800 条聚合关系。达到边数上限时，一跳邻域优先保留与中心节点直接相连的边。
分组框不占节点名额。底栏的关系总数只计算两端都在当前可见节点内的关系。

#### Details：从图追溯到证据

节点详情展示具体 kind、位置、标签、所属 Component、语义邻居计数、文档注释与 marker，以及原始
入边/出边和快照源码。邻居计数与原始关系条数分开展示：一个邻居可能对应多条调用或引用证据。

关系详情展示具体 kind、confidence、两端节点、位置，以及每条 Evidence 的 basis 与 confidence。
聚合用于减少画布噪声，详情保留原始证据供读者核对。

Directory 详情列出捕获到的直接子节点及标签；目录没有源码文本，其存在不代表所有内容都已捕获。
没有单一源码位置的 Package/Module 通过 declares 展示贡献文档。节点关联的文档诊断入口跳转到
diagnostics，并填入对应路径。

### diagnostics：独立查看分析缺口

diagnostics 汇总捕获诊断和图解析诊断，支持按路径、代码或消息搜索。条目保留位置、相关对象、关系
及可用的 outline，帮助读者解释某个文件为何缺失、某种关系为何无法确认。

标签数字只统计采集缺口和图诊断，搜索和筛选不会改变它。默认的 Diagnostics 显示这两类记录。
Unresolved 显示未解析绑定，例如接收者来源未知的 `dynamic_call`。Boundaries 解释动态行为和外部依赖等已知边界。
All 展示全部记录。图分类的数量覆盖所有通道，筛选时与当前通道取交集。
采集缺口没有图分类，在 Diagnostics 和 All 中仍参与搜索。搜索支持路径、诊断码、消息、绑定原因和导入失败原因。

该页与 graph 共用快照，诊断数量不表示代码缺陷数量。confidence 表达静态证据强度，不是改动影响
概率；没有诊断不证明分析完备，没有边也不证明无依赖。

## 快照与边界

捕获复用 snapshot/diff 的 Git 跟踪和忽略规则，并继承其文件数、字节、符号链接及子模块边界。
纳入捕获范围的 UTF-8 文本作为 Document；二进制不参与构图。仅 source 标签的材料参与符号解析，
已选入的清单和构建配置可为 CodeGraph 提供模块身份、包入口和 TypeScript 输出布局，
详见[导入解析](codegraph.md)。配置、文档、资源和未知格式文本保留为 Document 上下文，
不因未进行符号解析而产生 unsupported_language 诊断。

物料分类统一消费 CodeGraph 的 TagMatcher；tooling 默认覆盖
`.idea`、`.vscode`、`.codebase`、`.devloop`、`.codex`、`.claude`、`.agents`、`.cursor` 等路径，
以及任意目录下的 `AGENTS.md`、`CLAUDE.md`、`GEMINI.md`。
RepoKit 在文档预算检查前按标签排除 tooling、dependency、binary 和 archive。
超过单文件捕获上限的材料在计算完整摘要时保留前 512 字节，供 CodeGraph 识别无扩展名的二进制文件。
文件头仅用于分类，不作为源码入图。超限文本仍报告 `document_byte_limit`，同目录的脚本正常参与分析。
同一 AdmissionPolicy 同时传给 `codegraph.Analyze`，保持选材与构图准入一致；被排除材料不占用文档预算；
构图还按所选快照中的 `.gitignore` 排除匹配文件，即使文件已被 Git 跟踪；嵌套规则和 `!` 例外由 Git 解释。
Git 内容快照仍按原有规则捕获这些文件。其他隐藏目录与普通说明文件仍按普通材料处理。
`.dockerignore`、`.gitignore`、`.env` / `.env.*` 等常见配置由共享 config 标签标注。

默认最多选择 10,000 份文本材料，优先保留配置和清单，其余按路径排序。单文档上限 2 MiB，总量上限 128 MiB。
每张图最多包含 2,000,000 个节点和 4,000,000 条关系。捕获完整性与图的解析诊断分别展示，不能将捕获成功解释为关系完整。

图中 Document、Directory 仍保留 NodeKind 和既有关系，物料角色通过 Tags 表达。

页面最多绘制 250 个节点和 800 条边，搜索结果最多显示 100 条。诊断在服务端先筛选再分页，
每页最多 100 条，Previous 和 Next 可浏览其余结果。展示限制不删除后端图事实。源码每次显示最多 400 行。

页面只读内存中的捕获内容，不按请求路径重新访问磁盘。点击 Refresh snapshot 才重新捕获和构图，
成功后整体替换上下文、图与源码，失败仍可浏览旧图。图、诊断、证据和源码请求携带发布版本。
即使工作树内容摘要相同，外部声明也可能变化，因此每次发布都更新版本。过期请求返回 HTTP 409。构图仍是 best effort，捕获期间的变化单独报告。

## 交付与验证

HTML、CSS、JavaScript、固定版本 Cytoscape.js 及其 MIT 许可证随 Go 二进制内嵌，
运行时无需 Node.js、外部 CDN 或数据库。第三方版本和完整性摘要在
`internal/viewer/static/vendor/README.md`。

viewer 的标准检查入口为 `make -C apps/cli format lint test build`。viewer 回归测试覆盖完整关系投影、快照源码一致性、
刷新失败和并发、捕获忽略规则、展示资源、loopback 边界及取消退出。修改前端后额外运行
`node --check internal/viewer/static/app.js`，并用实际浏览器验证搜索、图绘制、过滤、源码与刷新。

浏览器从 `/api/summary` 获取 `repository`、`components`、快照标识和构图状态。
初始状态为 `building` 时，`/api/summary?wait` 等待首次构图完成。进入 `ready` 后，
浏览器按当前层次和范围请求 `/api/graph`，按筛选与页码请求 `/api/diagnostics`。
