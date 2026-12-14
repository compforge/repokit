# Component 的 Depot

Component 的 `language`、`tools` 和可选 `depot` 均复用 common。
RepoKit 的 `ComponentBinding` 另保存 root、manifests 和 `toolEvidence`；发现证据不进入 Tool。
`Tool` 表示项目声明的开发工具，不代表该工具已经安装或可执行。

一个 Component 在当前 checkout 对应零个或一个逻辑 Depot，Depot 包含多个 Bin。
Bin 的 `path` 是规范化的 POSIX 仓库相对路径，`kind` 为 dependencies、output 或 cache。
不同 Component 可以引用同一物理 Bin；目录尚未创建、已经回收，不改变逻辑声明。
依赖安装的一次操作可以准备多个 Component 共享的 Bin。

## 静态发现

Go、Python、TypeScript 使用同一组 conformance 用例，inspect、diff、view 解释各自捕获版本的材料。
发现阶段不扫描忽略目录、不安装依赖、不执行构建工具。

当前原生规则：

- Node package.json 在安装根存在非空依赖声明、lockfile 或 workspace 成员模式时对应 node_modules。
  独立的无依赖 package.json（例如仅用 Node 内置能力的 scripts）不声明 dependency Bin；
  dependencies、devDependencies、optionalDependencies、peerDependencies 与 bundledDependencies / bundleDependencies 均属于依赖证据。
- uv 项目的 pyproject.toml 与安装根 uv.lock 对应 .venv。普通 Python manifest 不猜测虚拟环境。
- npm/Yarn package.json workspaces、pnpm-workspace.yaml packages、tool.uv.workspace members/exclude
  决定安装根。仅有父级 lockfile 不构成 workspace 成员关系。
- 成员模式支持相对目录、分段 `*` 和跨层级 `**`，支持排除；未支持的模式、畸形配置不猜测 Depot。
  Yarn PnP 不声明 node_modules Bin。
- 同一目录包含 Node 和 uv manifest 时，两类 Bin 放在同一个 Depot，不受主要 language 限制。

未知位置保持未声明。Go 全局 module cache、conda 全局环境、动态构建配置中的输出位置不自动发现。
静态布局和安装计划使用上述 dependency Bin。

## 显式观察与准备

```sh
repocli depot inspect --repo . --json
repocli depot prepare --repo . --component apps/web --timeout 10m --json
```

`depot inspect` 还用清理器共用的 CodeGraph 目录标签识别当前 checkout 的物理 Bin。
首次使用时，已有的依赖和构建产物也会出现在 `data.bins` 中。已声明路径保留准备状态和全部引用方；
仅由标签发现的目录显示为 `observed`，按最深 Component 边界归属，无归属时只在整仓查询中列出。
`data.components[].depot` 保留静态声明，包括尚未创建的 Bin。安装计划以静态声明与项目 recipe 为依据。

省略 `--component` 处理整个 checkout；重复指定可选择多个 Component。选择成员仍使用其 workspace
安装根，多个 Component 共用的物理 Bin 聚合为一项任务，每轮最多执行一次安装。报告保留选中 Components，以及每个 Bin 的
全部引用 Components、安装根、manager、command、inputs、fingerprint 和运行态结果。
未声明 Depot 不证明没有依赖；当前不准备 output/cache，也不安装语言运行时或升级依赖。

每个选中 Component 独立选择安装方式。其 Makefile 显式声明字面量 `depot` target 时，
在该组件目录执行一次 `make -f Makefile depot`；否则走默认的锁文件安装流程。项目 recipe
直接运行原生准备命令，可按需初始化 submodule。
每次调用独立执行，清除外层 Make 传入的 `MAKEFLAGS`、`MAKELEVEL` 等控制变量。两个入口 `depot prepare` 和
`worktree ensure --prepare` 使用同一规则。失败保留本次输出与退出码，结束本轮安装。

`--component web` 只准备 web。整仓执行时，web 与 server 的 Makefile 分别决定各自的安装方式。
成员共享物理 Bin 时，优先使用安装根 Component 的 target，并只执行一次。安装根未声明
target 时可由一个选中成员提供；多个成员争用同一 Bin 时报告歧义。独立 Component 不继承
仓库根 target。没有可识别 Bin 的 Component 也可以用 target 安装自己的工具。

`data.recipes` 按 Component 保留执行目录、命令、退出码和输出；`data.bins[].recipeRoot` 标识
负责该 Bin 的 recipe。准备显式调用项目 target，每条 recipe 在锁内执行一次；RepoKit 复核
Makefile、安装输入及声明的物理目录后发布回执。已有无回执目录保留原归属。未声明 Bin 时，
结果记录 target 的退出状态。默认安装器继续按有效回执复用。

Go 公共入口为 `depot.Inspect` / `depot.Prepare`。Python 原生依赖 API 仍独立执行；
各语言调用方也可直接消费上述版本化 CLI 结果，不作为原生 SDK 的隐式回退。

| status | 含义及 prepare 行为 |
|---|---|
| ready | 回执匹配当前输入。默认安装器复用；显式调用项目 target 后重新核验。 |
| present | 本地目录存在但没有回执。默认安装器保留目录；项目 target 执行后仍保留目录原归属。 |
| missing | 目录不存在；有 recipe 时安装，否则 `unsupported`。 |
| stale | 回执与输入不匹配或无效；有 recipe 时重新安装。 |
| unsupported | 位置或准备方式不支持；报告原因，不安装。 |
| unknown | 已开始安装后失败或中断，目录内容未确认；不能作为 ready 证据。 |

支持 npm ci、pnpm/Bun frozen install、Yarn classic frozen / modern immutable 和 uv sync --locked。
uv workspace 一次同步全部成员；不生成或更新锁文件。输入指纹绑定绝对安装根、lockfile、workspace 成员
manifest 与本地安装配置。验证复用共享相同的安装输入路径规则；共享 Bin 不扩大为安装根下全部源码。uv 清除继承的环境路径覆盖。symlink、嵌套 checkout 与含 tracked 文件的 Bin
不会作为安装目标。已有无回执目录不会被接管，`present` 不表示经过验证，也可能是先前失败留下的目录。

Go 准备在当前 checkout 的 GitDir 中持有独占的 `repokit-depot.lock`，覆盖重新观察、安装与回执发布。同一 checkout 的多个准备请求依序执行，等待者会重新核验计划和已完成的安装。准备期间的 checkout 使用保护覆盖物理外层 checkout，同一 clone 的其他 worktree 可以创建、准备和回收。Python 或旧版工具持有的 clone 独占锁仍会阻止准备进入。

锁等待受调用方 context 约束，安装阶段沿用该预算。每个进程最多 10 分钟且受整轮更短预算
约束；stdout 上限 4 MiB、stderr 上限 64 KiB，取消或超限终止进程组。真正安装失败后剩余 Bin 标为 `not_run`。

项目 target 启动前先检查其全部 Bin，再移除旧回执。移除中途失败或进程未能启动时，恢复本轮已移除的原始回执。
一旦安装进程启动，旧回执即失效。安装成功、输出为本地目录且输入复核一致后，原子写入包含 manager、fingerprint
和 generation 的回执。失败不回滚安装产生的副作用，也不发布 ready。若失败留下无回执目录，后续报告
`present`，需使用者核对或移除该安装目录后重新准备，工具不自动把它认作成功。

JSON 使用统一 envelope，`data.bins` 保留 action、executed、exitCode、stdout/stderr 和结构化 error。
`data.complete` 表示是否处理完请求范围，不等于所有 Bin ready；失败/不支持通过非零退出与 error 表达。
`data.phases` 和 `cost.phases` 提供 observe、lock_wait、install、verify、receipt 秒数，带 Bin 路径。
外层 cost.wallSeconds 是整轮墙钟时间，不应再加到阶段耗时中；verify 包含其内部重新观察。

## 回收

回执和执行状态属于 RepoKit，common 不保存命令、回执、占用或就绪状态。state 只协调生命周期、lease
与未完成删除，安装 recipe、指纹、执行过程及报告留在 depot。

Go 清理器遍历实际目录。CodeGraph 的 `DependencyTag` 和 `BuildOutputTag` 分别识别依赖和构建产物，例如 `node_modules/` 和 `dist/`。命中标签的目录可进入回收，项目无需为此配置 `.gitignore`、manifest、锁文件或安装回执。安装与验证复用仍各自核验回执。

仅有目录名 `target` 时继续遍历；存在 CodeGraph 确认的构建产物布局时，整棵目录可成为 Bin 候选。自动发现的候选包含已跟踪内容时，报告 `skipped: tracked_content`。索引读取失败或待恢复目录身份改变仍报告错误。

每个 Bin 按所在 checkout 及外层 checkout 的 Git index 核验。已跟踪内容、嵌套 Git 仓库和指向外部的链接受到保护。清理分别报告可释放和核验失败的路径，继续处理独立 Bin。dry-run 使用相同规则。显式 Bin 清理也接受项目通过 `worktree.outputs` 声明并忽略的其他目录。

## 验证输入与复用

Go/CLI validate 自动为输入范围内的 dependency Bin 记录 `depotWitnesses`，调用方无需维护第二份缓存。
证据绑定物理目录身份与准备回执内容；对应安装根的源码子树保守加入输入范围，防止子组件显式声明
遗漏 workspace 根锁文件和其它成员的 manifest。

缺失、无回执、回执无效或不支持的物理位置仍可执行真实检查，但不能复用历史成功。
开始执行前和整轮结束后复核这些证据；回收、替换目录或修改回执会使旧计划失效。
回执不是对所有依赖文件逐一校验的完整性证明，任意手工修改目录内部内容不在这一保证内。
outputs/cache 不作为 dependency witness，不因构建写入忽略的 dist 而使本轮自我失效。

未发现的外部依赖或动态资源仍应由调用方通过显式 input witnesses 或 DisableReuse 声明。
验证不隐式安装依赖，真实检查失败保留原始命令和输出。
