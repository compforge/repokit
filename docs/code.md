# Code

Code 是 RepoKit 的代码分析领域：结合仓库上下文、代码事实和项目规则，解释代码的用途、
规模、结构与质量，以及这些性质随改动发生的变化。分析报告提供可定位的证据和缺口；
是否修改代码、阻断交付或发布评审意见，由调用方决定。

## 能力与范围

| 子能力 | 关注的问题 | 当前状态 |
| --- | --- | --- |
| 声明大纲 | 大文件有哪些声明？类型有哪些成员、实现在哪几行？ | `repocli code outline --file <path>` 或 `--at <file:line:column>` / Go `CodeOutline` |
| 调用方查询 | 给定声明名在源码中的位置，哪些位置直接调用了它？ | 已实现：`repocli code callers --at <file:line:column>` / Go `FindCallers` |
| 下游调用查询 | 当前声明直接调用了哪些声明？ | `repocli code callees --at <file:line:column>` / Go `FindCallees` |
| 类型层级 | 哪些类型是祖先、后代，关系是继承还是实现？ | `repocli code hierarchy --at <file:line:column>` / Go `TypeHierarchy` |
| [Deadcode](code/dead.md) | 声明是否被使用、是否从声明的入口可达，以及改动前后的用途变化 | 已实现：`repocli code dead` / Go `AnalyzeDeadcode` |
| 规模与复杂度 | 文件和函数长度、类型的方法数量；后续可扩展嵌套与分支复杂度 | 规划方向，尚无对应命令或规则 |
| 耦合与结构 | 依赖范围、循环依赖团、跨模块调用与关系聚合 | 规划方向，尚无对应命令或规则 |
| 架构约束 | 项目声明的模块边界、允许的依赖方向及其违反证据 | 规划方向，尚无对应命令或规则 |

文件、声明、类型、语言模块和工程 Component 是不同的观察粒度。类型成员按语义归属统计，
不能只按同文件或词法嵌套判断；工程 Component 的身份和边界来自 Repository 分析。
子能力按实际需求实现，不为规划方向预建空包或统一规则引擎。

## 选择 Component

`code` 的所有子命令与 `view` 共用 Component 归属规则。省略 `--component` 时沿用各命令的默认范围。
传入相对仓库根的 Component 根目录可以限定分析材料。重复传入多个根目录时，它们在同一张图中分析。

```sh
repocli code callers --component lib --component app --at lib/api.ts:1:17
repocli code outline --component app --file app/run.ts
repocli code dead --component lib --component app --file lib/api.ts
```

文件归最深的 Component 所有。例如 `app/nested` 有自己的 manifest 或 Makefile 时，选择 `app` 不会纳入
`app/nested`。`.` 只选择根 Component。未知根目录和范围外的查询目标会报错。
只选择 `lib` 时，来自 `app` 的调用和继承关系不会出现在结果里。空结果仅对所选范围有效。

Go 调用方通过 `SymbolPosition.Components`、`OutlineTarget.Components` 和 `DeadcodeRequest.Components` 指定相同的根目录。
`OutlineFromGraph` 直接使用已有图的分析范围，需要选择 Component 时使用 `CodeOutline`。

## 先看文件结构，再定位实现

```sh
repocli code outline --file internal/service.go
repocli code outline --at internal/service.go:18:6
```

文件视图按词法层级展示声明，同层按源码顺序排列。同文件有明确归属的 Go receiver 方法挂在类型下。
每行给出声明范围和简短签名。`@18:6` 表示名称在第 18 行、第 6 个 UTF-8 字节列，可直接用于类型查询。
类型视图以该声明为根，列出静态图中确认的成员，跨文件成员带仓库相对路径。读取实现时按输出的行段取源码。

`--json` 的 `data.entries` 保留结构树、声明种类、名称、签名、源码范围和名称位置；`data.diagnostics` 记录文档、声明和成员归属的覆盖缺口。
CLI 在当前工作树读取源码。Go 调用方可用 `CodeOutline` 选择仓库输入，或用 `OutlineFromGraph` 投影已有图；后者的覆盖取决于该图保留的声明与关系。
文件视图只构建目标文件的图。类型视图纳入绑定所需的仓库上下文，Go receiver 方法限定在声明所在包。

Go 调用方可以在同一份报告上反复调用 `EntriesInRange(path, firstLine, lastLine)`，按文件和闭区间行号取相交声明及其祖先。结果沿用原树顺序和源码位置。Go、TypeScript 等语言的绑定保留 CodeGraph 提供的声明头，Python 赋值绑定按名称展示。

## 从声明查调用方

在仓库中运行 `repocli code callers --at service.go:12:8`，把位置指向函数、方法或构造器的声明名。文件路径相对仓库根，行号和 UTF-8 字节列号从 1 起算。可先用 `rg -n --column` 定位名称。命令按需读取当前工作树中的文件，每处静态调用单列调用者、调用位置和 CodeGraph 的置信度。`--json` 额外保留声明、关系证据和分析诊断。

在 TypeScript 中，`new Session()` 有唯一显式构造器实现时，使用 `constructor` 关键字的位置查询调用方。
类字段 `#close = () => finish()` 中，使用 `=>` 的位置查询函数体对 `finish` 的调用。
如果字段可以被重写，初始值不足以确定后续 `this.#close()` 的调用目标。见[导航用例](../apps/cli/internal/cli/testdata/code/typescript/session.ts)。
在[实例方法覆盖示例](../apps/cli/internal/cli/testdata/code/typescript/methods.ts)中，`update` 内的调用指向 `replacement`。
`reset` 在调用前换成了新实例，因此查询 `Item.run` 的调用方只会返回 `reset`。

`callers` 和 `callees` 从指定声明开始分析。`callees` 沿调用和依赖寻找目标，`callers` 可能扫描快照内所有准入文档来寻找引用。可重复传入 `--component` 限制候选范围。用 `--json` 查看 `data.snapshot` 中的[文件清单和读取统计](codegraph.md)，其中 `readCount` 包括搜索时读过但未参与语义分析的文件。语义诊断只覆盖此次分析涉及的文档。

默认输出提示采集缺口、图诊断、未解析调用、动态与外部调用记录，以及按需跳过的导入。
用 `--json` 查看 `data.coverage`。其中 `goal`、`level` 和 `status` 说明本次分析目标、深度和进度。
`documents` 是已发布的文档数，`pending` 与 `unindexed` 可能重叠。发现过程完成后仍可能有未解析调用。

- `missed`、`dynamic`、`external` 按调用记录计数。`callees` 只统计所选声明内的调用。
  `callers` 的未解析调用尚无确定目标，因此统计已分析文档内的调用记录，不能据此推断遗漏的入边数。
- `diagnostics` 与 `deferredImports` 覆盖本次发布。`deferredImports` 按导入点计数，同一导入的绑定和使用处不会重复计数。

`--json` 中，`data.diagnostics` 保留输入和图诊断，顶层 warning 指向这些记录或快照诊断。
`data.remarks` 沿用 CodeGraph 的分类，`passed` 统计成功解析的关系，`missed` 保留未解析的绑定，
`analysis` 说明动态行为、外部依赖等已知边界。两类备注均可按源码位置检查。
例如 `callees` 跳过本次查询无需读取的模块时，`analysis` 中的 `deferredImport` 标明导入来源。
找不到模块时，仍可在诊断中看到缺失的导入。

调用关系只按该声明的图身份查询。接口方法可以有指向接口契约的调用边，具体实现只能获得 CodeGraph 实际解析或推断出的入边。空结果表示已分析范围内没有发现对应调用。查询范围遵循 CodeGraph 的分析材料准入规则。函数作为值传给框架时，可以有读取引用而没有直接调用。判断未引用或入口不可达的候选见 `code dead`。

`repocli code callees --at service.go:12:8` 沿相反方向列出一跳调用。每个调用点单独一行，包含调用位置、被调用声明的位置及置信度。同一函数被调用两次会出现两行。嵌套函数体内的调用归属于对应的声明。

## 从类型声明查层级

```sh
repocli code hierarchy --at types.ts:12:7 --direction parents
repocli code hierarchy --at types.ts:12:7 --direction children
repocli code hierarchy --at types.ts:12:7
```

`parents` 递归列出基类及实现的接口，`children` 递归列出派生类型及接口的实现类型。默认 `both` 从选中的类型分别向上和向下展开。要包含兄弟类型，从共同祖先查 `children`。RepoKit 在 Symbol 层用参数化 Cypher 查询当前类型的直接父类型或子类型，沿出边查父类型，沿入边查子类型，按深度优先展开。每条关系保留 `extends` 或 `implements`、对端声明及置信度。多继承的共享祖先或循环中的类型再次出现时，保留这条边并标记 `already shown`，每个方向内只展开一次。

`--json` 输出深度优先排列的关系条目，`depth` 从 1 起算，关系保留 CodeGraph 记录的方向和证据。范围取决于快照和静态绑定。Go 接口嵌入可产生 `extends`，struct 嵌入表示组合；基于方法名集合推断的接口实现保留 `speculative` 置信度。动态基类等未解析关系可结合诊断查看。

## 运行 CLI 自测语料

从仓库根运行 `go test -count=1 -v ./apps/cli/internal/cli -run '^TestCodeCorpus$'`。每个子用例从[语料目录](../apps/cli/internal/cli/testdata/code)对应的 Go、Python 或 TypeScript 源码创建临时仓库，经 CLI 查询工作树。可用 `-run '^TestCodeCorpus$/python/typed_receiver'` 单独复测 Python 的同名方法。

[用例预期](../apps/cli/internal/cli/code_corpus_test.go)按声明位置和调用位置核对双向查询，覆盖导入别名、重复调用、不同类型的同名方法，以及无调用者的声明。运行 `-run '^TestCodeCorpus$/.*/outline$'` 可核对三种语言的文件大纲、类型成员归属，以及 Go 跨文件 receiver 方法的位置。类型层级和文件范围的 deadcode 另有独立断言。Python 的 `poll(c: Clock)` 只应调用 `Clock.tick`，正向和反向查询都排除同名的 `Gauge.tick`。Go 回调测试同时核对函数参数调用指向的函数文字量及其内部调用。

## 与底层能力的边界

- **CodeGraph** 提供通用代码事实与查询：声明、成员、命名空间、源码范围、依赖关系及证据。
  它服务 Code 分析，也可以支持 Repository / Component 识别、Diff / Impact 与 View。
  CodeGraph 不归 Code 领域独占，不拥有 RepoKit 的工程 Component、项目阈值或交付策略。
- **Repository / Component 识别** 综合 manifest、构建配置、目录布局和可用的代码组织事实，
  确定工程上下文。Code 分析消费这些结果，不根据目录名称另行发明一套组件归属。
- **Code 子能力** 拥有分析范围、指标或候选规则、项目配置解释、证据呈现和版本比较。
  所需通用语言事实不足时，补足 CodeGraph 或其上游表达；不在 RepoKit 重写语言解析与绑定。
- **Diff / Impact 与 View** 可以复用同一份捕获内容和底层事实，各自拥有影响传播与展示策略。
  共享基础设施不要求这些能力归入 Code，也不允许把裁剪后的局部图当作完整仓库事实。

底层契约见 [CodeGraph](codegraph.md)，工程上下文见 [Repository](repository.md)。

## 分析契约

### 事实、规则与证据

事实描述可观察结果，例如函数占用的源码范围、类型拥有的方法或模块之间的调用边。
规则说明何时值得关注，例如长度阈值、允许的依赖方向。报告应能解释具体值、适用规则、
源码位置及证据；事实和判定不能合并成无法追溯的质量分数。

未来的规模规则需明确计数口径、语言及文件类别，区分普通源码、测试、生成物与依赖材料。
关系分析需声明粒度和关系种类，避免把成员归属边当成调用，或把同一目标的重复调用次数
当成依赖对象数量。大量入边、高密度关系或循环是结构信号，不能单独证明职责或分层错误。
没有项目架构声明时报告观察到的关系；违反分层的结论需要对应的明确约束。

### 范围与完整性

报告保留快照身份、候选范围、实际分析范围与诊断。文件或符号筛选可以只影响返回结果，
不能悄悄删掉判定所需的外部调用者。静态关系不等于运行时执行，弱推断不等于确定调用；
缺失材料、未解析关系或预算耗尽时，没有发现问题不能表述为已经证明代码健康。
具体范围和完整性要求由各子能力声明，见 [Deadcode](code/dead.md)。

### 版本比较

比较的两侧各自使用同一快照的源码、位置和关系，保留匹配缺口；不拼接不同版本的证据链。
子能力按自己的语义区分历史状态与本次变化，支持解释新增、改善或恶化。
Deadcode 已实现候选身份匹配和用途变化分类，具体字段与限制由其文档维护；
其他能力实现时复用快照和比较原语，不提前统一尚未出现的报告模型。

## 文件组织与实现

```text
docs/
├── code.md                  # Code 领域定位、公共约束与能力索引
├── code/
│   └── dead.md          # deadcode 使用方式、规则、结果与实现边界
└── codegraph.md             # 多个上层能力共享的代码事实与仓库适配

toolkit/go/
├── callers.go / deadcode.go # FindCallers、AnalyzeDeadcode 与公共类型
└── internal/
    ├── code/
    │   ├── navigation/  # 声明定位、下游调用与类型层级
    │   ├── callers/     # 声明位置与直接调用证据
    │   └── dead/        # deadcode 流程、规则、比较与所属测试
    ├── analysis/            # 共享捕获、构图与分析原语
    └── codegraph/           # 共享 CodeGraph 的仓库适配与查询
```

各 Code 子能力复用 analysis 的快照与共享代码事实，CLI 展示位于 `apps/cli/internal/cli/code/`。
公共命令与 SDK 入口按实际使用需求演进，目录归属本身不要求新增一层转发 API。

各子能力的行为契约和 case 随实现维护；目录迁移保留现有 spec/case 及验证场景。
