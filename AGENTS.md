# RepoKit

## 项目定位与边界

RepoKit 是 Repository 理解与操作工具包：结合仓库布局、代码、Git 版本和工具链解释仓库，
并提供可组合的操作。公共 API 提供结果与诊断，CLI 将这些能力映射为命令；调用方拥有业务流程与决策。
能力覆盖布局与组件识别、代码关系、变更与影响分析、仓库状态、Git/Forge 操作、构建及包工具约定。
这是职责范围；各语言的实际支持以公共 API 与专题文档为准。

### Home 连接 remote 与 local

RepoKit home（`~/.repokit`）是 remote 与 local 的桥梁：连接 Forge / Git remote 上的 Repository、
PR、Comment 与本机分散位置的 clone、branch、worktree。RepoKit / repocli 结合远端事实和 Home
中的配置、登记与辅助信息操作本地仓库，提供 Git / Forge 操作及 validation 的规划、执行、历史查询。

- 远端拥有远端分支、PR、权限与默认分支等事实；本地 Git 拥有本地分支、提交、index、工作区及 worktree。
- Home 保存访问配置、仓库登记、身份关联、操作来源、观测与执行历史；各类数据按自身契约保留。
  Forge / Git 是对应事实的权威来源。观测及辅助结构有时效、可回收；代码不得预期它们永久存在。
- 目录表达对象身份和归属，信息直接存于对应层级；按需要选择标记文件、短文本或原子 JSON。
  不重复建立身份映射，不机械增加 `observations/`。布局、配置、存储协议与回收统一维护在 [Home](docs/home.md)。
  布局与清理遵循 [文件组织思路](docs/home.md#文件组织思路) 和
  [资源生命周期](docs/home.md#资源生命周期)：按归属定位对象，各领域提供可独立调用的
  cleanup；全局 clean 协调顺序及关联资源重新判断，保留资格与实际操作由所属领域核验。
- `clean` 主要清理 Home 及其登记指向的 worktree，按领域生命周期核验；缓存删除不能改变公共对象身份，
  也不删除远端对象。Comment ID 与结构性回复关系由 Forge adapter 从远端恢复。
- 操作按需联动三处信息：例如创建分支时核验基线、修改本地 Git、记录创建来源；push 后核验远端并更新观测。
  跨 Git、Forge 与本地记录不构成原子事务，结果必须保留已确认的效果、失败步骤与未确认状态，不能盲目重试。
- state 管理身份关联、观测和生命周期；Git / Forge 执行各自操作，validation / Depot 管理各自领域证据。
  CLI 是公共能力的命令入口，调用方拥有任务、session、验证门禁与合并策略。

### 核心概念与职责

RepoKit 从 **Repository、Component、Directory、Document、Symbol** 五个层次看待仓库。
按任务选择从哪一层入手、需要查看哪些关系，以及何时切换到其他层次。
CodeGraph 负责 Symbol、Document 和 Directory 三层的构图与查询。Repository 根和 Component 根是目录在当前快照中承担的工程角色，可以落在同一目录。
RepoKit 根据仓库布局确定文件归属，聚合组件依赖，按 Component 组织构建和验证。module、package 的含义由各语言的声明和解析规则决定。
详见[仓库的五个观察层次](docs/repository.md#仓库的五个观察层次)。

| 概念或组件 | 身份、关系与职责 |
|---|---|
| Repository / Checkout | Repository 是 Forge 与仓库路径组成的稳定身份；Checkout 是本次读取或操作的本地工作区。同仓可以有多个 clone/worktree，目录位置不进入公共仓库身份；无法确定远端身份时保持未知。 |
| Component / Product | Component 属于 Repository，是 lint、test、打包等工程操作的粒度；优先依据 manifest、其次 Makefile 识别。文件归最深组件，workspace 声明另行决定安装根。Product 与 Component 可以多对多，RepoKit 不从目录推断产品关系。 |
| Snapshot / Comparison | Snapshot 标识捕获内容并报告缺口；Comparison 配对前后版本、文件变化及源码。布局、图、位置和显示源码必须属于相同版本，前后版本的证据路径不能混用。 |
| Fragment | Fragment 记录编辑和两侧源码归属。调用方决定如何组合这些片段。 |
| CodeGraph | 共享 CodeGraph 提供语言声明、成员、命名空间、绑定关系与证据，是 Code 分析、Repository / Component 识别、Diff / Impact、View 等上层能力可复用的底层能力。RepoKit 拥有工程语义和分析策略；Component、Changeset、Testset、Workset 不进入通用图模型。 |
| Code | 结合仓库上下文、代码事实与项目规则分析代码质量，拥有各子能力的范围、判定、诊断与版本比较。现有子能力包括调用导航、类型层级与 deadcode；规模、耦合与架构约束是后续方向，详见 [Code](docs/code.md)。 |
| Configuration | 用户级访问配置，按 Forge 实例解析 provider、API host 与凭据；与可回收的 repository 状态分开，契约见 Home 的配置小节。 |
| State | 核心业务组件，拥有仓库身份与关联、观测复用、checkout 生命周期、状态发布与恢复。Git 是下层事实与操作适配，由 state 调用，不反向更新 state。持久化目录中的本地键见 Home 专题。 |
| PullRequest / Forge | PR 由目标 Repository 与仓内编号确定；源仓、分支、revision 和状态不参与身份。Forge 适配平台读写与查询，观察层维护显式启用的刷新和持久化；调用方拥有关注范围、时效要求、进程生命周期与业务动作。 |
| Depot | common 声明 Component 的 Bin；`depot` 观察、准备依赖、管理回执及耗时，state 只提供 checkout 生命周期与 lease 协调。 |
| Validation | 项目 Makefile 定义检查语义，工具包拥有规划、执行、输入证据、历史与复用；调用方决定依赖准备时机、检查要求和门禁，不维护第二套检查缓存。 |

Forge、Repository、Component、Product 复用 quality-harness common 的中立身份；RepoKit 持有本次布局、
文件归属与工具证据，不把 checkout 路径或调用方策略加入共享身份。语言、工具和目录是元数据，
验证默认按 Component 自身输入与环境判定复用；项目通过显式输入声明表达跨组件依赖。

Changeset 是变更在对应版本中存在的 Document，变更 Symbol 是查询起点；Testset 是独立发现的测试候选，
只有其成员能成为测试推荐。Workset 是所选源码、测试及按需引用的辅助文件实际入图的集合；
完整目录保留用于解析，未选中源码不因 import 自动解析，空测试集合也不证明没有受影响测试。

Component 在自己的 Makefile 中声明 `depot`、`format`、`lint`、`test`、`build`。职责、入口和缺省行为见 [Component 的五个 Makefile 扩展点](docs/repository.md#component-的五个-makefile-扩展点)。

### 主流程

| 入口 | 必要工作与输出边界 |
|---|---|
| tree / inspect | tree 查询同版本路径、类型与已知角色；inspect 读取必要配置，解释 Repository、Component、语言与工具证据。不依赖构图，也不执行项目代码。 |
| snapshot / diff | snapshot 捕获内容身份与完整性；diff 独立捕获前后内容、文件状态与 patch，按需派生同版本布局或拆分 Fragment。 |
| impact | 从前后布局确定变更归属，独立发现 Testset；按版本建立有界 Workset 和 CodeGraph，再查询影响、投影测试候选并保留证据与缺口。 |
| code dead | 完整快照图提供引用证据；全仓或文件范围筛选候选，diff 前后节点作为入口追踪用途变化，区分本次变化和相关历史候选。分析规则与公开边界由消费者声明，结果不授权删除。 |
| view | 捕获内容和布局，构建共享代码图；图、结构上下文和源码作为一个版本展示与刷新，不经过 impact 的候选裁剪。 |
| state / Git / Forge 操作 | 调用方提供目标与参数；state 协调 checkout 生命周期及状态更新，Git/Forge 适配执行实际动作。操作前实时核验，结果不确定时先核对事实再决定重试。 |
| format / lint / test / validate | 仅匹配各 Component 本地 Makefile 的候选 target，缺失则跳过；显式 format 后重新规划检查。默认规划 lint/test/build，组件按需声明 build，三项共享并发上限。lint/test 成功 Run 按组件及显式扩展输入复用，执行仍核对整轮一致性。 |
| depot inspect / prepare | 按 Component 选择、按物理 Bin 聚合；只读观察或显式锁定安装，保留逐项结果和阶段耗时。validate 不触发安装。 |
| worktree ensure | 按显式 repo、名称、分支和基线，在主 checkout 的 `.worktrees` 下创建或复用 checkout；核验身份、登记状态；显式 `--prepare` 组合依赖准备并保留逐阶段结果。 |
| worktree overlap | 只读比较两个或全部 checkout，报告共同基线上的文件、行、符号重叠与依赖影响，保留分析缺口。 |
| worktree merge | 合并相同 HEAD 的两个 checkout 中未提交的修改，保留双方 index，支持预览和来源 tree 校验。 |
| clean | 遍历已登记仓库，协调 worktree、Bin、各领域缓存与 validation 清理；数量为软上限，保护候选允许超额，维护不续期访问。 |
| stats / upgrade | stats 只读汇总保留历史、日志与容量并报告读取缺口；upgrade 由 CLI 显式查询和安装 Release，不访问目标仓库。 |

各入口按需组合输入选择、内容捕获、结构识别和代码分析，不强制经过包含全部分析的 prepare。
`DiffReport.Inspect` 复用已经捕获的内容，`GraphFromSource` 消费调用方已有的只读视图。
新增命令复用这些能力，不按命令名称维护重复的 diff 事实，也不将调用方工作流塞入通用图或快照。
help/version 不访问目标仓库，成功调用不初始化文件日志。

## 代码地图与核心模块

```text
repokit/
├── toolkit/
│   ├── go/                   # 独立 Go module；公共 API 与分析实现
│   │   ├── repokit.go        # Tree / Inspect / Snapshot / Diff / AnalyzeImpact / Graph
│   │   ├── fragments.go      # Fragment 公共 API
│   │   ├── validation.go     # 验证公共入口；实现归 internal/validation
│   │   ├── fingerprint/      # 通用输入指纹接口与确定性摘要
│   │   ├── depot/            # Bin 运行态观察、依赖准备与回执
│   │   ├── worktree/         # checkout 生命周期与 Depot 的应用层组合
│   │   ├── state/            # 仓库状态业务、checkout 生命周期与共享存储
│   │   ├── config/           # 用户配置与 host 级 Forge 访问解析
│   │   ├── git/              # 显式 Git 操作、分支创建/发布、tag 发布与 rebase 恢复
│   │   ├── forge/            # 平台 PR 查询、写入与观察
│   │   └── internal/
│   │       ├── analysis/     # 捕获、布局、构图与分析编排
│   │       ├── code/         # Code 分析领域，消费共享代码事实与仓库上下文
│   │       │   └── dead/ # 用途、可达性、候选规则与前后版本比较
│   │       ├── git/          # Git 底层适配：材料读取、refs、push、互斥与恢复记录
│   │       │   ├── env/      # checkout 环境隔离
│   │       │   ├── process/  # 原生 Git 操作、对象批读与子进程执行
│   │       │   └── worktree/ # checkout 拓扑与 worktree 操作
│   │       ├── project/      # 结构识别、组件归属与工具证据
│   │       ├── diff/         # patch 与变更行
│   │       ├── fragments/    # 源码归属、片段拆分和编辑覆盖
│   │       ├── impact/       # 变更起点、测试候选与影响结果
│   │       ├── codegraph/    # 共享 CodeGraph 适配、仓库解析与查询
│   │       ├── action/       # Component Action 的 Makefile 适配、调度、执行与结果汇总
│   │       └── validation/   # 验证范围、参数规划、输入核对、历史与复用
│   ├── typescript/           # 原生 Node 工具包；src/state、git、forge 各有职责
│   └── python/               # 原生 Python 工具包；state、git、forge、validation
├── apps/cli/                 # 独立 Go module；工具包消费方
│   ├── cmd/repocli/          # 进程生命周期、信号与退出码
│   └── internal/            # CLI 参数/展示/日志、统计、升级与本地 viewer
├── conformance/              # 多语言共享布局、Git、状态与验证契约语料
├── docs/                     # 各能力的模型、机制与完整契约
├── go.work                   # 本仓 Go 模块联合开发
├── VERSION                   # 仓库与 CLI 发布版本
└── Makefile                  # leaf 验证约定与显式全仓检查、构建
```

Go 工具包和应用分别拥有 go.mod 与 internal，应用只能消费工具包公共 API。工具包不依赖 Cobra、
HTTP 展示、CLI 日志或调用方门禁；viewer 只展示分析结果与捕获源码。库负责验证输入约束，不能依赖 CLI 预校验。
各语言的原生 API 直接完成解析与操作，不依赖 repocli 或 Go。Python 的显式 `repokit.cli`
入口独立消费已安装 repocli 的版本化协议，不作为原生 API 的隐式回退。
文件名识别目录由固定版本 Go 依赖生成，共享语料校验语言间的身份、版本、归属与诊断契约。

## 关键约定

1. **分析只读，操作显式。** 分析与规划不修改 index、工作区、配置或依赖，不执行目标仓库代码、构建脚本或测试，也不自动下载依赖、初始化子模块或写远端。静态模型不能解释的行为报告为缺口。
2. **事实、推断和完整性分开。** 已知结果与未知部分同时保留，失败不转成空集合。inspect 的布局观察、snapshot 的内容捕获和 impact 的分析完整性独立；`complete: true` 不证明运行时依赖或测试覆盖完整，命令成功也不证明目标项目正确。
3. **内容版本与范围明确。** 同一分析复用同版本材料；删除、重命名及配置变化使用各自版本。源码读取、解析和扩展受时间与容量约束，缓存只复用适用上下文中的事实，截断结果不能标为完整。测试推荐不反向扩大生产源码 Component 集合。
4. **生命周期由业务组件协调。** state 拥有状态复用、更新和恢复；目录存在或缓存命中不授权删除、合并。Git 默认保护脏工作区，强制行为和 lease push 必须显式指定；副作用成功后的记录失败不能变成可盲目重试的动作失败。
5. **调用方拥有工作流。** 任务归属、目标选择、操作顺序、验证门禁、合并授权和清理时机属于调用方；Repository 访问配置由 RepoKit config 统一解析，也可显式传入连接参数。RepoKit 不读取调用方配置或保存其 session。取消与预算使用 Go context、TS AbortSignal/timeoutMs、Python Event/timeout；库不隐式创建 CLI 日志或 timeline。
6. **契约随 owner 维护。** 全局核心模型、职责与约束直接维护在本文件；能力细节归对应 `docs/<topic>.md`，实现约定归子项目 `AGENTS.md`。公共 API 和版本化 JSON 各自承担契约责任，内部算法及语法树保持私有；新增语言按实际需求接入，不预建空 SDK。各语言能力集合可以不同，共有能力的行为必须一致，包括身份、默认值、配置解析、结果与错误语义、持久化和副作用；不得以语言差异解释行为偏差。共享能力使用 `conformance/` 语料验证，配置和历史沿用同一 RepoKit home 与领域存储协议。
7. **公共仓保持中立。** 不包含内部地址、个人机器路径、凭据或公司专属逻辑。项目、工具包与导入名使用 RepoKit / `repokit`；CLI 二进制和命令名为 `repocli`，用户状态目录为 `~/.repokit`。
8. **代码改动同步版本。** 同一 PR 修改代码时 bump 根 `VERSION`，默认 patch，新增功能或不兼容变更按 SemVer 选择 minor/major；仅文档改动无需升级。源码构建从 VERSION 注入 CLI 版本，发布 tag 和独立包版本见发布契约。

9. **按目标模型演进。** 设计与实现不受历史数据和旧调用方兼容性约束；直接收敛到明确的职责与契约，不为旧结构保留兼容读取、双格式或迁移支线。

## 开发验证

通过 `repocli validate` 统一规划与执行实际改动的 leaf Component 的 format、lint、test 检查。
默认验证覆盖各组件已声明的 build，CLI 组件 `apps/cli` 的 build 验证可执行文件。验证目录为 `toolkit/go`、`toolkit/typescript`、`toolkit/python`、
`apps/cli`；根 `make format/lint/test` 仅提示、不递归，显式全仓检查使用 `make check`。
根 `make build-all` 汇总构建，`make install` 只安装 CLI。TS 先安装包依赖，Python 使用 `uv sync --locked`。
关键行为用隔离临时仓库和多语言语料验证，不能运行被分析项目的测试来替代分析器自身的回归。

## References

- [README.md](README.md)：判断能力边界、开始使用或接入。
- [仓库结构识别](docs/repository.md)：tree / inspect、Component、语言与工具证据。
- [Home](docs/home.md)：remote/local 桥梁、目录与身份、配置、观测、存储及清理。
- [Commit](docs/git-commit.md)：候选 index、明确范围、原生 hooks 与提交结果核验。
- [Git](docs/git.md) / [worktree retention](docs/worktrees.md)：查询、操作、checkout 拓扑及回收保护。
- [PR](docs/pr.md)：Forge 身份、读写、持续扫描和观察生命周期。
- [Snapshot](docs/snapshot.md)：内容捕获、摘要与完整性。
- [CodeGraph](docs/codegraph.md)：图模型、材料准入、语言解析与关系证据。
- [Code](docs/code.md)：代码分析领域、共享事实边界与子能力组织。
- [Deadcode](docs/code/dead.md)：全仓、文件范围与 diff 依赖入口，候选变化、可达性及风险。
- [Impact](docs/diff.md) / [使用方式](docs/diff-usage.md)：影响范围、测试候选、缺口与 CLI 参数。
- [Fragment](docs/fragments.md)：源码归属、变更拆分及覆盖校验。
- [代码图浏览](docs/view.md)：viewer 的版本、展示与刷新契约。
- [Depot](docs/depot.md) / [Makefile 验证](docs/validation.md)：依赖准备、检查规划、执行与结果复用。
- [验证历史查询](docs/validation.md#验证历史查询)：保留 Run 的列表、单次证据、缺口与历史成本。
- [SDK 错误契约](docs/errors.md)：SDK 结构化错误、cause 链及共享 JSON/text 表达。
- [CLI 输出契约](docs/cli-output.md)：统一输出结构、结果与诊断、证据、退出状态及兼容性。
- [日志](docs/logging.md) / [统计](docs/stats.md)：执行记录、timeline、重放与只读统计。
- [Forge Releases](docs/forge-releases.md)：远端 Release 查询、确认发布与未知结果恢复。
- [发布](docs/release.md) / [CLI 更新](docs/upgrade.md)：模块与包版本、构建、发布和安装。

- [Rebase](docs/git-rebase.md)：显式历史改写、冲突恢复、精确 lease 发布与未知结果核验。

- [Branch 创建](docs/git-branch.md)：显式基线、改动携带、精确 stash 与恢复证据。

- [普通分支发布](docs/git.md#普通分支发布)：固定 commit、远端确认、只读恢复和 upstream 结果。
