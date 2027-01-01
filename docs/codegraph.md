# CodeGraph

共享 CodeGraph 是 RepoKit 各上层能力复用的底层代码事实与查询能力，可支撑
[Code 分析](code.md)、Repository / Component 识别、Diff / Impact 与 View。
工程 Component 的识别与质量规则由 RepoKit 结合仓库上下文判断，不进入共享图内核。

同一快照的 Symbol、Document、Directory 共享 CodeGraph 的构图结果。
类型层次查询使用只读 Cypher，GoGraph 通过 `GraphReader` 访问与原生查询相同的公开投影。
RepoKit 直接读取原生依赖投影，
用文件两端各自的归属构建 [Component Graph](repository.md#component-graph)。[代码图浏览](view.md) 可在这些视角间切换。

普通仓库和 monorepo 共用同一条依赖链路。Symbol 的跨文件关系投影为 Document 依赖，
再按路径聚合为 Directory 依赖。Directory 可以对应 package、module、Component 或普通子目录。
RepoKit 根据依赖两端的文件归属计算 Component 依赖。同一 Component 内的跨目录调用仍保留目录边。

清单文件（manifest）同时描述项目提供的身份和它声明的依赖。判断 import 是否指向仓内时，
优先看本仓提供了哪些 module 或 package。比如一个 Go module 可以在 `require` 中引用同仓的另一个
module。import 提供跨 Document 使用的线索，具体引用到哪个 Symbol 还要结合导出、别名和使用点
绑定。即使没有显式 import，Go 同一 package 内也可能存在跨文件调用。

[调用导航](code.md#从声明查调用方)与全图构建共用快照准入、Component 归属和 TypeScript 声明环境。
RepoKit 先列出 Git 输入中的普通文件，按 `--component`、忽略规则和路径筛选候选文档，再把候选路径和
Component 交给 `codegraph.NewSession`。除忽略规则和可选的 TypeScript 声明摘要外，文件内容按需读取。
声明名的行和字节列转换为 `SymbolRoot` 的零基字节偏移。CodeGraph 按 O2 的 `Callers` 或 `Callees`
目标选择文档，RepoKit 用报告的 `SubjectID` 查询直接调用边。反查调用方时，搜索可能读取所选范围内的全部准入文档。

调用导航的 `snapshot.snapshot` 使用 `catalog:sha256:` 前缀，标识路径和对应的 Git 对象 ID 或工作树文件大小、修改时间。
它无法证明工作树全文内容相同。指定提交时固定到提交 ID，暂存区按首次枚举的对象 ID 读取并在返回前复核索引。
工作树在一次查询内复用首次读取的字节，返回前复核文件清单及元数据，并逐字节复查读过的文件。
发现变化时查询失败。复查无法提供原子快照，要求可重复结果时可在 Go API 中指定提交。

文件清单最多容纳 100,000 条路径。`snapshot.fileCount` 记录清单内的普通文件数。
`readCount` 和 `readBytes` 统计按路径去重后的实际读取量，包括忽略规则和声明摘要，复查不重复计数。
读取预算默认为 10,000 个文件、合计 128 MiB、单文件 2 MiB。超大候选文档会被跳过并报告诊断。

全图构建时，RepoKit 将选定的 Document 一次交给 `codegraph.Analyze`。CodeGraph 解释 `package.json`
中的静态包入口和子路径，以及 `tsconfig.json` 中显式的 `rootDir` 和 `outDir`。
例如，测试导入的 `dist/work.js` 尚未生成时，可以沿输出布局定位到唯一的 `src/work.ts`。
调用方在 `Options.Imports` 中按导入位置给出的目标优先，包括显式空目标。

局部构图时，RepoKit 复用同一快照的配置提取结果和候选路径创建 CodeGraph `ImportResolver`。
命中的目标按原有范围和预算入队，保留 `package_entry` 或 `typescript_output` 证据及
`constrained` 置信度。只有实际纳入工作集的源码才能绑定 Symbol。对于同名包和条件导出等
未决入口，RepoKit 可保留弱候选供 impact 探索。即便只捕获到一个备选文件，也不能据此确定调用目标。

Impact 为每个版本保留一个反向索引 `ImpactIndex`，将声明证据与仓库解析出的导入、包成员和配置规则一起用于路径排序。
文件种子可以经过 Document 层的 `depends_on`，再按原始关系 ID 取回操作种类、位置和置信度。
声明种子独立查询，避免同次变更中的文件种子扩大声明的影响范围。`located_in` 只描述物理归属。

CodeGraph 构建并查询带证据的局部代码关系图。RepoKit 负责仓库定位、内容捕获、材料准入与仓库上下文；
共享 CodeGraph 负责语法、声明与语言绑定事实，RepoKit 不根据名称或结构边重新推导语言规则。
每张图属于一个内容版本；图、关系位置和显示源码使用同一份捕获内容。前后版本分别构图和查询，
不能把两侧的边拼成一条证据路径。CodeGraph 聚合文件和目录依赖，消费者决定工程归属、路径排序、测试推荐及 Web 布局。

RepoKit 通过共享 [`compforge/codegraph`](https://github.com/compforge/codegraph) 获取跨语言声明类别、
源码范围、细分语义依赖。公开值模型来自 `codegraph/pkg`，影响查询保留原始 relation kind 与证据，仅投影仓库查询所需的节点身份。构图时通过 `Options.Components` 提供组件根和清单，通过 `Options.Imports` 提供导入候选；import 的探索与影响关系、配置继承、
Go package 关系和测试候选仍由 RepoKit 负责。

diff 通过 `codegraph.Batch` 汇集同一版本的事实，显式采用 `AnalysisAdmission` 的实体粒度，保留核心声明及 dependency bridges，
按需发布节点；仓库捕获层已确定的材料范围保持不变，包括显式测试候选。view 默认以 O1 发布同样粒度的符号与依赖，可显式选择 O0 或 O2。
省略的局部变量仍参与语言绑定，修改行由保留的所属声明覆盖；无法定位时使用文件级保守种子。
`MaxNodes` 和 `MaxRelations` 约束共享图的发布规模。控制流、到达定义和类型收窄单独消耗 `FlowSteps`。
影响分析和 `GraphFromSource` 的默认控制流预算为 800 万步。仓库浏览与声明导航（outline、callers、callees、hierarchy）共用 `RepositoryResources`，所有分析级别的控制流上限均为 6,400 万步。超限时保留错误，避免静默缩小查询范围。
SDK 调用方可以用 `CodeGraph.Resources.Analysis` 设置分析上限。`view` 用户按阅读目的选择[分析深度与覆盖范围](view.md#分析深度与覆盖范围)。

## 概念

CodeGraph 的 Go 前端使用 Go 标准库解析源码，Python 前端使用 Gopy 的 AST 和符号表，
TypeScript、TSX 和 JavaScript 共用 TypeScript Go SDK。各前端提取的事实经共享 Semantic IR 和分析流水线
生成依赖关系，图后端通过 GoGraph 提供 Cypher 查询。
**Document** 是共享图的输入材料及节点，**Directory** 表达已接纳材料的祖先路径。
`located_in` 从子节点指向直接物理父节点，沿 Symbol → Document → Directory → Directory 逐层查询。
NodeKind / RelationKind 表达实体与关系；source、documentation、resource、tooling、
generated、dependency 等物料分类使用 Tags。Language 保存 grammar，Gitlink 保存子模块 commit，
清单元数据和格式语义独立于路径标签。

具体声明通过 `declares` 关联 Document，词法嵌套通过 `encloses` 表达。源码发生点与 `BindsTo` 是导航事实，
与声明依赖分开消费，不把 Reads/Writes/UsesType/Captures/UsesResource 压成泛化引用。
RepoKit 使用共享 `codegraph/pkg` 的开放 RelationKind，仓库专有关系扩展同一个类型。

**File** 是 RepoKit 对某一版本中仓库相对路径的称呼，file/symbol 投影服务于查询，不替代共享图的具体节点类别。
**Symbol** 表示文件中的具名声明，包含所属作用域和该版本的源码范围。
同名方法通过 owner 区分，例如 `A.work` 与 `B.work`。行号用于定位，不充当跨版本身份。
显式 import 指向的名字可以先作为 binding 节点存在；这证明引用了该名字，不证明已经找到其声明。
Module 节点表达语言层面的聚合，例如 Python 模块的整体引用、Go 的 package。

**Relation** 是有方向的语法关系，记录关系种类和证据位置。依赖方向为引用方到被引用方。
关系种类与确信度独立。`confidence` 为空表示有确定关系（JSON 省略该字段），`strong` 表示强推断，
`weak` 表示弱推断。共享 CodeGraph 的调用边保留原生 `exact` / `constrained` / `speculative`、relation ID、完整 Evidence 数组和发生位置。
Evidence 记录各自的 basis、confidence 和可选支撑位置；仓库解析规则继续使用关系上的 basis。这里的确定性针对受支持的静态关系，不表示运行时一定执行；强弱档位不是概率。
解析器以 `basis` 记录解析依据。Python 的可见但未证明优先级的路径提供强推断；
仅从文件目录匹配模块名提供弱推断，即使只有一个匹配也不升级为确定关系。

关系按用途区分，查询必须显式选择：

| 关系 | 含义 | 可用于影响传播 |
| --- | --- | --- |
| `imports`、`reexports` | 明确解析的本地 import、导出别名 | 是 |
| `calls` | 共享 CodeGraph 支持的静态调用 | 是 |
| `reads`、`writes`、`uses_type`、`captures` | 值读取、写入、类型使用、闭包捕获 | 是 |
| `uses_resource` | 静态资源依赖 | 是；只有此类关系证明资源影响已建模 |
| `aliases`、`extends`、`implements`、`overrides` | 别名、继承、接口实现、方法覆写 | 是 |
| `depends_on` | 文件或目录之间的聚合依赖 | 文件种子可沿文件依赖传播，路径保留原始操作证据 |
| `binds_to` | 源码发生点到目标的绑定 | 否；调用方可用它定位触及改动行的依赖证据 |
| `package_member` | Go 编译单元的隐式依赖 | 是，按 package 粒度 |
| `config_extends` | 显式配置继承 | 是 |
| `contains` | 文件或声明拥有子声明 | 反向投影已到达的声明至所属文件，不访问兄弟声明 |
| `config_scope` | 目录暗示的配置适用范围 | 仅定位分析缺口 |

**Graph** 持有单个版本的节点和关系。**Path** 是查询得到的关系证据链。
**Diagnostic** 记录实际提取、配置解析和探索预算的缺口。未知依赖目标不生成边；共享图报告的未解析调用保留为局部诊断。
**QueryResult** 给出候选节点到查询起点的置信度优先关系路径，路径保留关系的原生 confidence、仓库推断 basis 和源码 Evidence。

## 流程

```text
可读文件目录 + 关系种类 + 扩展上限
  → 创建空图和解析所需的目录元数据
  → 调用方加入待探索文件
  → 将预算内文件提交共享 Extractor，按队列顺序消费 Facts，解析仓库内目标
  → 按需展开确定目标、有限歧义候选和 Go package 成员，继续提交新发现的文件
  → 将 Facts、组件和有路径或配置依据的导入候选交给 CodeGraph Batch，调用 Analyze 发布图
  → 从共享图取得声明和静态调用，组合仓库上下文关系
  → 返回共享 Graph、ImpactIndex、实际解析文件及 Diagnostic
  → 沿有目标的关系反向查询，返回候选节点的稳定置信度优先 Path
```

Go 的 `_test.go` 分组属于语言编译语义，与调用方是否将它作为候选无关。

## 关键设计

### 提取事实与绑定上下文

Facts 保存完整单文件材料，探索过程中不构图。before / after 共享有界 Extractor，
各自的 Batch 依据该版本的材料与上下文重新绑定，目标删除或配置变化不会复用旧关系。
声明及原始关系直接取自共享 Graph。文件级影响分析从 DocumentDependencies 读取依赖，依据原始关系 ID 还原每条路径的证据和置信度。

Go 模块根和有路径、配置依据的 Python / JS / TS 模块目标分别进入 `Components` 和 `Imports`；
Python 祖先初始化文件仍是加载依赖，只有模块目标参与符号绑定。
全目录同名匹配的弱候选服务于影响探索，语言绑定继续依据自身规则及局部诊断。

### 局部构图由业务范围驱动

调用方加入的文件沿 import 展开中间入口、re-export 和有限候选目标。文件目录为解析提供候选，
未进入 workset 的源码无需建立 AST。完整目录用于解析引用和配置，独立的源码准入集合限制实际解析；
以裁剪快照代替建图边界会丢失解析依据。Changeset、Testset 和 Workset 的范围由 [impact](diff.md#comparison-and-analysis-scope) 定义，
未选中组件的生产源码不因 import 或测试归属而自动准入。

构图和查询有不同的生命周期。RepoKit 的 `NewBuilder` 接受单个版本的文件目录和构建选项，创建空图；
`Add` 接受一批入口，批量提交已知文件的提取任务，按入口和依赖队列顺序有界展开，探索结束后一次构图。随后 `Result` 提供图、声明、解析范围及缺口，
其 `Query` 只查询这些关系，不读取源码。`Build` 是已知探索文件列表时的批量入口，使用同一个 Builder。
构图入口没有 test dir 或 diff 参数；查询中的起点和候选是普通节点身份。

diff 将 changeset 和 testset 一起作为入口；未指定测试目录时使用全部受支持源码作为候选入口，展开为有界 workset；变更声明与关系查询复用该版本的同一共享图。
这里的“增量”是同一次分析里逐步扩展局部图，前后版本使用独立 Builder。
一次 diff 内用有界内存缓存共享路径和内容都未变的单文件事实，分析结束后释放；
每个版本仍按各自的文件目录和配置重新绑定关系，文件与构建预算也分别执行。
`Result` 重新组合仓库关系和当前共享图事实，避免增量解析后的旧诊断或关系残留到新结果。

包与模块解析需要文件名及 manifest/config 元数据索引；这些与源码 AST 解析分开。
diff 的 workset builder 为各自内容版本准备 manifest 图，服务依赖解析；组件识别不依赖构图。Go 模块路径来自
Document declares Module，JS 包名来自 Document 的 manifest 属性；适配层不另行推断这两类身份。
清单分类通过 manifest tag 表达；模块解析依据 `Manifest` 与声明关系，不受标签规则开关影响。
共享图中的 Directory 与 `located_in` 保留路径结构，影响分析的 file/symbol 投影不将其视为声明或调用。
RepoKit 校验 Go 构建配置、跟踪 TypeScript 配置继承，并在工程识别时读取依赖与 packageManager。
CodeGraph 没有提供的仓库行为不能通过一个 manifest 分类推断。manifest 的解析预算与源码 workset
分开，不占用源码文件数限额。view 由实际选入的 Document 构图，省略的 go.mod 不暗中提供模块声明。
扩展深度和文件数受请求约束，达到边界时保留已经证明的引用，并输出 Diagnostic。
workset 内所有源码都提供声明；查询种类决定是否消费本地调用关系及相应缺口，而非另设详细文件范围。

### 通用源码事实与消费者上下文分层

共享 CodeGraph 负责语言识别、声明具体类别、源码范围和其支持的调用关系；RepoKit 不复刻其声明类别
或范围算法。RepoKit 的适配层保留既有报告与节点身份，并继续提取 import、导出、Python 静态路径上下文和
配置事实，因为这些信息服务于仓库级解析与测试选择策略。impact 无需识别 AST；原始位置和诊断使用共享类型。

共享 CodeGraph 的语法、声明和未解析调用诊断保留 subject、location 和 outline 计数，
由 impact 输出为局部 observation。import、导出与动态加载仍由 RepoKit 的仓库级 resolver 处理，
共享图库在不同仓库解析上下文中的 import 缺口不能重复当成最终缺口。

RepoKit 根据 CodeGraph 的 `Capabilities(language)` 判断能否提取声明。当前支持 Go、Python、JavaScript、
TypeScript 和 TSX。Java、Rust、C/C++、Ruby 等文件保留 Document 身份，变更分析使用文件级起点。
箭头函数通过变量声明取得身份。
多个名称共享 Go 声明范围时保留 outline 歧义诊断，不任取一个名称。Python 赋值和 JS/TS 解构等未覆盖
声明不能提供符号级起点；未被符号范围覆盖的变更由 diff 使用文件起点，Go 的影响传播始终保持 package 粒度。


Python 采用有界静态求值：跟踪受支持的变量、导入别名、文件相对路径和字面量序列，按语句顺序处理路径变更。
无条件插入到已知搜索前缀的目录可以证明查找优先级；append、未知分支和延迟执行的函数体不能证明优先级。
分支合流只保留一致的值和路径前缀，参数与局部赋值会遮蔽外部绑定，未知路径写操作使既有前缀失效。
一次 import 使用它所在位置的上下文，后续路径操作不会追溯影响它。搜索根目录自身及其祖先不会被误当成模块的包初始化依赖。

该模型不执行 Python，不模拟 import hooks、模块缓存、跨模块副作用或任意函数调用。未知目标的依赖操作不生成关系，
求值预算耗尽保留诊断；普通数据与无关控制流本身不构成依赖缺口。AST 规模、求值步数和字面量展开都有上限。

### 关系证据与声明归属分开

`A.work` 的变更不能仅沿 `contains` 到达 `A.other`。反向查询只遍历指定的关系，
不会因为两个符号属于同一个文件就创造调用关系。依赖路径可以包含中间 File、Symbol 和 Module。

对测试的直接 named import，diff 采用“导入了变更符号即相关”的粒度，不要求测试实际调用它。
本文件调用支持 Python/JavaScript/TypeScript 中指向唯一模块级函数声明的裸标识符调用；
参数、赋值、局部声明等引起的绑定冲突有明确候选时生成推测调用边；无目标时省略该关系。
方法动态分派、嵌套函数目标、箭头函数目标、赋值别名、任意值引用及完整类型推导不在此支持范围内。
箭头变量仍可作为变更声明和 import 目标。

Module/namespace/default import 保持模块粒度，Go 保持 package 粒度。
跨文件路径到达一个 importing File 后，会继续按文件粒度传播。
这些是明确的静态近似，不声称完整运行时调用图。

### Best-effort 可达性

确定边和推测边都参与推荐，关系的 confidence 与 basis 保留在解释路径上。
歧义 import 与条件导出把已捕获的候选目标记录为推测边；完全未知的动态目标不记录。
这允许推荐存在误报和漏报，空结果不是独立性证明。

查询按 exact、strong、weak 三档分别寻找最短依赖路径，原生 constrained 归入 strong，speculative 归入 weak；先选最强可达档位，
再比较依赖距离和关系步数。三次有界搜索保留在后续弱边处可能更优的短弱前缀，避免单标签贪心丢失解释。
contains、package_member 和 reexports 的距离为 0，其余参与影响传播的关系为 1。
声明起点不会立即扩大到它自己的整个文件；已到达的其他声明可沿 contains 投影至文件，
不反向进入同文件的兄弟声明。遍历阶段只保存通向起点的前驱边，
输出时为请求的候选恢复路径，避免为所有中间节点重复复制完整路径。
环路终止、关系过滤、版本隔离和取消检查是查询契约；文件归属不会凭空生成依赖边。

配置解析器通过独立资源目录读取同版本中显式引用的子模块 JSON。它遵循内核的输入边界；
资源不可读与文件缺失分别报告，配置变化仍影响其父仓消费者。

图是一次分析的内存结果；本包不提供持久化索引、图数据库、全仓调用图或后台服务。
CLI 的 diff 结果和参数见 [diff-usage.md](diff-usage.md)，业务流程见 [diff.md](diff.md)。

## Source admission

The captured file catalog supplies reference and configuration context; it is not an
instruction to parse every source. Internal builders accept an optional `SourceFiles`
admission set. A nil set preserves unrestricted catalog expansion for other consumers;
an explicit set bounds parser submission and dependency expansion, including Go package
members. Known excluded references remain in the overlay with `source_scope` diagnostics.
Impact owns Component/Testset selection and interprets these planned boundaries as
observations; the generic builder has no Component or test-discovery policy.

## 从调用方的只读视图构图（Go）

`GraphFromSource(ctx, source, GraphOptions)` 消费一个已有的 `GraphSource`，不重新捕获仓库。
调用方可在 `GraphOptions.CodeGraph.Components` 指定组件。省略时，每轮按接纳的 Makefile 和 manifest
确定组件边界。`view` 使用同一份捕获的组件目录，`impact` 使用前后各自的目录。
`Repository.GraphComponents()` 只向 CodeGraph 提供组件根和清单路径，调用方再按需补入 Go 模块名和 TypeScript 声明。
视图通过 `SnapshotID`、`ReadDirectory` 和 `ReadSource` 提供身份、直接子项和内容；调用方保证固定视图的身份与字节一致。`OpenGraphSource` 可用于
独立分析：commit/index 输入固定捕获，未指定版本时支持工作目录及没有 `.git` 的源码目录；
目录读取是调用期间的观察，可能遇到并发变更。子仓库和子模块的工作目录是父仓视图的边界。
已捕获 review 必须直接复用它自己的视图。

调用方先确定 Repository、Component 或 diff 所需的材料范围，通过 `CodeGraph.Scope` 指定路径范围，`Select` 选择候选文件格式。
RepoKit 在调用 `ReadDirectory` 之前检查目录范围、标签与祖先忽略规则；工作目录只读取允许进入目录的
直接子项。捕获快照通过 `NewSourceTree` 建立内存索引，保留同一版本的路径和字节。
目录命中 `Admission.ExcludedTags` 或祖先 Git ignore 规则时剪去整个子树；允许进入后，才读取本目录
`.gitignore`，再判断其 Document 与子目录。嵌套与否定规则由隔离临时仓库中的 Git 解释，
已排除或范围外子树的规则无需读取。仍会影响候选材料的规则不可读或超限时明确失败。
忽略规则元数据分别受 `MaxDocumentBytes` 单文件和 `MaxSourceBytes` 累积字节上限约束。

准入后的材料按 metadata、`Prioritize`、路径排序，再应用图的文件数、单文件字节和总字节上限。
默认剪去 CodeGraph 标记为 `dependency` 的子树，例如 `vendor/` 和 `node_modules/`。
显式 `CodeGraph.Admission` 可指定自己的材料策略。完整仓库图在共享快照上应用同一依赖边界，
快照摘要仍反映完整捕获的字节。Impact 的局部补料在构建 import 候选前应用同一内置依赖分类。
仓内不同模块可通过各自的清单建立绑定，外部 import 仍保留源码事实。
调用方需包含建图所需的清单。`IsSourceMaterial` 识别源码或清单格式，工作目录与 commit/index 视图
使用同一套材料准入规则。
`go.mod` 等清单作为 Document 交给 CodeGraph，模块名和关系不由 RepoKit 或调用方重新解析。
`GraphResult` 保留 Graph、`analysis.GraphReport`、实际接纳的 Sources 和单独的 InputDiagnostics。
图身份由 `Graph.Snapshot()` 读取，沿用调用方的快照身份。
仓库图、代码导航和影响分析通过 `GraphReport.Gaps()` 读取按源码位置排序的诊断和分析备注，再按各自的范围筛选。
仅检查 `Diagnostics` 会遗漏 `Remarks.Missed` 中的未解析目标和 `Remarks.Analysis` 中的动态调用等记录。

`RetryOnBudget` 默认关闭，严格消费者保留结构化预算错误。允许局部覆盖的调用方可显式开启，
预算失败后在同一 context 期限内按有序输入前缀缩小图；被省略的材料和实际发布字节保持一致。
读取失败、材料预算和图缩减均有诊断，不能把不完整图解释为不存在依赖。

`SourceRoles(path, graph)` 提供 source、manifest、lock、test、entrypoint 和 handler 等职责提示。
Go 运行入口只消费 CodeGraph 的声明事实，不能用 `main.go` 文件名证明入口；Python/Node 命名与框架
角色是仓库约定提示，不等同于已证明的框架绑定。测试命名标签由 CodeGraph 的 `TestTag` 提供，测试发现与 deadcode 排除共享它；RepoKit 不再维护后缀列表。
测试支持文件（如 conftest.py）可以具有 test 角色，
并不自动成为 impact 的可运行测试候选。调用方决定如何评审、是否执行或如何构造上下文。

接入按目录枚举的视图时，`ReadDirectory(ctx, path)` 返回 `SourceDirectory`，其中的 Directories
和 Documents 都是仓库相对的直接子项，不递归枚举。已有捕获视图可将其 `SourceFiles` 目录交给
`NewSourceTree` 并复用其 `ReadDirectory`，继续用原视图提供身份和读取字节。

`IsSourceMaterial` 是格式识别，消费方升级时必须显式迁移材料排除策略。例如 review 可在
`Admission.ExcludedTags` 中选择 dependency、test_fixture、generated、tooling、cache 与 build_output；
所选标签由调用方决定，不能再依赖输入适配器或格式 helper 隐式过滤路径。

### TypeScript 声明环境

`GraphFromSource` 和使用它的 `repocli view` 优先接纳所选的 workspace 清单、`tsconfig.json` 和仓库根下的
`.codegraph/typescript.json`。最后一项是可选的 CodeGraph 声明摘要，供 TypeScript 和 TSX 使用。
没有摘要时仍可从源码和清单构图。RepoKit 不扫描本机依赖目录、不安装包，也不执行目标仓库代码。

仓库维护者可在构图前用 [CodeGraph 声明生成器](https://github.com/compforge/codegraph/blob/main/docs/frontend/typescript.md#声明环境)
从对应版本的声明生成一个 JSON 对象，连同源码一起纳入快照。例如以下摘要只在 `app` 下声明全局对象 `runtime`。

```json
{
  "root": "app",
  "globals": {"runtime": {"value": "Host"}},
  "types": {"Host": {"properties": {"label": "string"}}}
}
```

范围、标签、忽略规则、`Select` 和文档预算同样约束摘要。预算重试只使用保留下来的材料。
已接纳的摘要格式错误或类型引用无效时，构图报错并标明路径。
调用方在组件上指定的 `TypeScriptDeclarations`、`TypeScriptLibrary` 或自定义 checker 优先于快照摘要。
`repokit.ViewSession.TypeScript` 可以显式指定所有组件共用的声明。[view 的声明环境文件](view.md#使用-typescript-第三方声明)
同时提供两者。声明摘要供名称绑定使用，内置 checker 在同一轮查询外部成员和仓内属性。
外部文件既不占用仓内文档数，也不进入图节点、依赖端点或源码预览。

`repokit.ViewSession.Graph` 在工作树捕获后复用同一份 Repository 布局。构图前，根据 Component
的 Depot 准备 `TypeScriptLibrary`。构图后，根据相同布局将 Document 依赖归属到 Component。
安装目录选择和本机缓存读取由 RepoKit 负责。`Graph` 和 `GraphFromSource`
仍只使用指定输入。

## 资源引用

RepoKit 显式启用 CodeGraph 的 `semantics/nodejs.ResourceReferences()`，识别
`new URL("./template.html", import.meta.url)` 这类静态文件引用，包括受支持的导入别名。
diff 和完整仓库 view 均启用该适配；`GraphFromSource` 仍使用调用方显式传入的 CodeGraph 配置。
引用不要求经过 `readFileSync` 等读取函数；API 语义由 CodeGraph 的独立适配包提供，
RepoKit 不重复识别函数名，也不从普通字符串猜测依赖。

diff 的变更集或显式构图入口中的资源随工作集作为 Document 加入，和源码共同受 MaxFiles 约束。
引用关系保留原始 ID、位置和 Evidence；局部初始化变量的依赖桥保留在影响查询中。
影响分析分别查询变更前后的图，因此删除或重命名仍可通过旧版本的资源找到相关测试。

本次接入不扫描整个资源目录，也不递归补齐所有 URL 目标。目标未进入工作集时保留
`resource_not_loaded`；动态模板、变量路径等保留 `unresolved_resource`。有明确引用的资源
变更可以提供已知依赖路径；没有引用证据的资源仍报告未建模影响。资源引用本身不证明读取、
打包或运行时执行，动态 `Bun.build` 等构建输入仍需要进一步的静态事实支持。

RepoKit 直接依赖包含语义 lowering 的 CodeGraph 版本。共享图的依赖经过同一个投影入口，保留
`RelationKind`、ID、位置、confidence 与 Evidence；不会重新合并为泛化的 `references`。
影响策略明确选择传播种类，资源分类只认 `uses_resource`。源码发生点通过 `NodeKind.IsOccurrence()`
识别，`binds_to` 用于导航，不进入声明依赖路径。仓库特有的 package/config 等关系扩展同一个开放 enum；
仓库输入、候选范围和查询策略由 RepoKit 拥有，语言绑定与依赖语义由 CodeGraph 拥有。
