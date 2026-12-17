# Worktree retention

RepoKit owns local worktree maintenance. A checkout carries a branch; a branch may carry a PR.
Remote PRs and local branches do not require a checkout. Removing a checkout retains branch refs,
PR observations and shared validation history.

The global `repocli clean` and `repocli worktree clean` call the same `state.CleanWorktrees`
service entry with the policy below. Global cleanup additionally traverses recorded repositories
and expires repository state after 30 days; that threshold does not change worktree retention.
See [repository cleanup](home.md#清理与回收).

## 创建与复用

```sh
repocli worktree ensure topic --branch topic --base main --remote origin --repo . --json
repocli depot prepare --repo .worktrees/topic --component web --timeout 10m --json
```

`worktree ensure <name>` 对应 Go `worktree.Ensure`：必须显式提供 `--repo`、branch 和创建基线 Base。
name 是单个目录名，与 Git branch 独立；拒绝空名称、`.`、`..`、绝对路径和路径分隔符。
RepoKit 解析 repository 的主 checkout，统一创建在 `<primary>/.worktrees/<name>`；从软链接、子目录或
linked worktree 调用仍定位到同一个主 checkout。无法定位主 checkout 时报告错误，调用方需通过
`--repo` 指定主 checkout。位置参数不接受路径，也没有 `--path` 覆盖。
`--remote` 指定已配置的 remote，此时 Base 是远端分支名；省略 remote 时 Base 是本地 revision。
底层 `state.EnsureWorktree` 接收解析后的路径，负责创建、复用和登记。

| action | 行为 |
|---|---|
| created | 分支不存在，解析并固定基线 commit 后创建分支和 checkout；远端基线必须先成功 fetch。 |
| resumed | 分支存在但未 checkout，在指定的新路径恢复它；不刷新或重置到 Base。 |
| reused | 路径已注册且实际 checkout 属于同一 clone、同一分支，保持其 HEAD、脏文件与创建时间。 |

存在但未注册的目录、不同仓库/分支、detached checkout、leaf symlink、其它路径已 checkout 的分支以及
失效注册均报告冲突或核验错误。不会接管目录、prune 注册、移动分支、reset/rebase 或清理其它 checkout。
创建阶段使用同一 repository lease 与 Depot/cleanup 互斥，锁内重新列举注册并验证身份。
预算来自调用方 context / CLI `--timeout`；Git 只读查询最多 5 秒，fetch/add 单步最多 2 分钟。
锁等待没有额外 30 秒截断。跨进程非协作 Git 操作不受 lease 管理，执行后的核验仍需保留。

结果返回 name、checkout、branch、headSha、action、confirmed、writeAttempted 和新分支的 baseCommit。
`writeAttempted` 表示尝试执行 worktree add；fetch 的本地 tracking ref 更新单独计入 base 阶段。
创建后的核验失败为 unknown，不能据此盲目重试；失败不会删除已经创建的目录或分支。
confirmed 后的创建时间记录或状态发布失败放在 diagnostics，不撤销已确认成功。

非零退出时，Home 的每日命令日志按同一 `run_id` 关联 `command.failed` 和每个未就绪 Bin 的
`worktree.bin_not_ready`。命令记录可用的 error code、checkout 确认状态与依赖就绪状态；
Bin 记录 manager、action、错误码、安装器退出码及可识别的原因。需要安装器原始输出时，传
`--output <path>` 保存完整 JSON 结果，失败日志的 `result_path` 指向成功导出的文件。
状态发布在释放 Git lease 后执行，避免与 cleanup 的锁顺序冲突。ensure 只刷新目标分支及其 checkout 的观测。

`cost.phases` 报告 inspect、lock_wait、inventory、branch、base、create、verify、record、observe
中实际发生的阶段。`ensure` 不隐式安装依赖；调用方决定是否继续运行 `depot prepare` 和验证。
通用生命周期判断归 state，checkout 拓扑与 worktree 操作归 internal/git/worktree，原生 Git 查询和创建归 internal/git/process，限时命令执行归 internal/git/process/command，refs、push、互斥与恢复记录机制归 internal/git；任务与 session 归属留在调用方。

## Checkout writer

主 checkout 和 linked checkout 均可登记一个写入者。调用方提供稳定的 owner 字符串；
`repocli worktree writer claim --repo <checkout> --owner <id> [--pid <pid>] [--ttl 30m]`
原子返回 `claimed` 或 `busy`，相同 owner 再认领会续期。
`writer status` 返回当前持有者，`writer release --owner <id>` 只释放匹配的认领。
写入者 PID 存活或 TTL 仍有效时保留记录。纯查询无需认领。
`worktree ensure --owner <id> [--pid <pid>]` 在同一次拓扑加锁期间认领目标，然后准备依赖。
CLI 清理、显式删除和 Bin 回收遇到活跃写入者会保留该 checkout。
操作期间使用的共享目录锁仍保护验证和准备过程。

## Policy and ordering

Each clone defaults to five linked checkouts, with the newest three kept intact.
`~/.repokit/config.json` can override these defaults. Repository settings in
`~/.repokit/repositories/<repo-key>/config.json` take precedence across all checkouts of that repository.

```json
{"worktree":{"max_count":5,"max_prepared":3,"outputs":[]}}
```

Each clone ranks existing linked checkouts once by creation time, newest first. The primary checkout
is excluded. The limits satisfy `0 <= max_prepared <= max_count`.

| Rank | Action |
|---|---|
| 1 through `max_prepared` | Keep the entire checkout and skip Depot inspection. An unprepared checkout occupies a slot. |
| Above `max_prepared` through `max_count` | Keep the checkout and release eligible dependency and output Bins. |
| Above `max_count` | Remove the entire eligible checkout, including its local contents. |

When all linked checkouts fit inside `max_prepared`, no ranking or Depot inspection is needed.
Missing registrations and stale Home records are still reconciled.
Cleanup reconciles each clone to these retention windows. The limits are upper bounds.
Cleanup never creates a checkout or prepares a Bin to fill an empty slot.

A successful removal leaves the directory, its Git worktree registration and RepoKit's checkout
record absent. A missing linked directory takes no slot. Cleanup retires its prunable Git
registration and reconciles Home, including after an interrupted removal. Explicitly locked
registrations are preserved. Repeating cleanup succeeds.

Protection skips the action at that rank. Other checkouts keep their original ranks. These
windows provide a buffer for concurrent sessions using recent checkouts. Use a Git worktree
lock to pin an older checkout. Worktree maintenance uses local Git and Depot evidence only.

Creation time is recorded by the Python and Go worktree creation APIs in the checkout's Git
administration directory (`repokit-created.json`, schema 1, `created_at` in Unix nanoseconds).
Missing creation times sort **before all recorded times**; equal/unknown times sort by path.
No commit timestamp or filesystem mtime is substituted. CLI overrides apply only to that run.

## Protection and environment ownership

The invoking checkout, primary checkout, detached checkouts, explicit Git worktree locks,
in-progress Git operations and ancestors of registered nested checkouts are protected.
Eligible checkouts are removed whole with one `git worktree remove --force`, including dirty,
untracked and ignored files, dependency directories and initialized submodule clones. Cleanup
prioritizes disk reclamation; it does not save or archive uncommitted contents. Local branch refs
and their commits remain. Explicit worktree locks remain protected because removal never uses
double force. Environment ownership and inventory errors do not block whole-checkout removal;
these checks apply only when releasing environments from surviving checkouts.
The Go CLI discovers Bin candidates by walking the selected worktree. It checks each Bin against
its owning and enclosing Git indexes and holds exclusive checkout use through deletion. The middle tier releases directories tagged as dependencies or build outputs by CodeGraph.
Preparation receipts and ignore rules are optional for tagged Bins. A failed Bin is reported
with its path while independent Bins remain eligible. See the [Depot cleanup rules](depot.md#回收).
The enclosing checkout and its gitlink revision survive. Worktree release actions
list the selected directories in `binPaths`, including during dry-run. Explicit Bin cleanup
can also release ignored directories declared in `outputs`.
Go worktree operations serialize topology changes using `CommonDir/repokit-topology.lock`.
Depot preparation serializes installers in one checkout using `GitDir/repokit-depot.lock`
and holds checkout use protection through receipt publication. Both operations take a shared
lease on `CommonDir/repokit-worktrees.lock` so clients using that file exclusively still
exclude them. Automatic ensure maintenance tries both topology leases without waiting. Explicit Git worktree locks
are the interoperable way to pin an otherwise clean checkout during use by another process.
During Go validation and formatting, a shared OS lock on the checkout directory protects
it and shared locks on enclosing checkout directories protect physically nested users.
Worktree retention and explicit Bin cleanup try an exclusive lock on the directory being
reclaimed. They report `skipped / checkout_in_use` on contention and retention continues
with the next eligible checkout. Dry-run checks the same locks. Process exit releases the locks.
Explicit Go SDK removal (`state.RemoveWorktree`) takes the same exclusive checkout lock.
A busy target returns `state.checkout_in_use` before invoking Git removal, including with `Force` set.
This protocol applies to Go cleanup on macOS and Linux. External Git commands and
editors do not acquire these locks.

Skipped/failed actions are reported individually. Protected resources can leave counts above
the limits; limits do not bypass protection checks. Git operations and identity are checked again
at the mutation boundary. Partial environment deletion is reported and can be retried.

## Entrypoints

The native Python cleanup operation is `repokit.state.clean_worktrees`. PR writes refresh only
the affected observations and never trigger filesystem maintenance. Choose cleanup explicitly
with `repocli clean` or `repocli worktree clean`; both share the same reclamation service.
`worktree ensure` also calls that service automatically for clone-local capacity maintenance (see below).

The Go implementation lives in `toolkit/go/state`; the CLI directly calls this package.
Python provides a toolkit only: the `repokit-worktree` console entry point has been removed.

```sh
repocli worktree clean --repo /path/to/repository --dry-run --json
repocli worktree clean --repo /path/to/repository --max-count 5 --max-prepared 3
```

Dry-run projects the same actions and paths as execution. The [CLI result envelope](cli-output.md)
puts actions, errors and remaining counts in `data`. The prepared count is unknown (`null`)
when any surviving checkout skipped Depot inspection. Errors return nonzero.

Both implementations keep `repokit-releases.json` in the checkout's Git administration directory.
Each pending relative directory is bound to its device/inode identity before deletion. This
ownership evidence survives removal of the dependency receipt and allows a later clean to resume;
a replacement directory is retained with an error. Python preparation refuses a pending release.
Go cancels Git process groups and waits for the Git process before releasing the repository lease;
in-process environment removal checks cancellation between entries and preserves the journal.

Deletion journals are stored outside disposable environments. Inspection of a middle-tier checkout retires records
whose directory is already absent, completing an interrupted deletion before later preparation.
Dry-run only observes these records. A different directory identity at the same path remains
protected; recovery never authorizes deleting a replacement directory.

## Checkout with dependency preparation

`repocli worktree ensure <name> --repo <repository> --branch <branch> --base <ref> --prepare --json` composes
checkout confirmation and Depot preparation in `toolkit/go/worktree.Ensure`. State owns checkout
lifecycle; Depot owns Bin discovery, receipts and installation. Ordinary checkout creation and reuse require no dependency installation.
Prepare only a Component that needs dependencies with `depot prepare --component <root>`.
Reserve `ensure --prepare` for explicit checkout-wide preparation.
`depot inspect` is a query, never a mandatory preflight before preparation.

Preparation selects each Component’s literal Makefile depot target or its default installer under the [Depot contract](depot.md).
The flat checkout report remains available together with `preparation` and `ready`. If creation
succeeds but preparation fails or remains unverified, outcome is `partial`, `confirmed=true`, and
`ready=false`. Do not recreate or remove that checkout: inspect each Bin and resume preparation.
`ready` requires complete observations and ready Bins; a receipt-free existing directory is only
`present`. Costs include checkout phases and individual Depot phases. Validation is independent.

## Cleanup time budget

Both cleanup commands interpret `--timeout` (default `2m`) as a cumulative processing budget
for each worktree. Inspection, size estimation and removal or environment
release share that worktree's budget; processing other checkouts does not consume it.
A timed-out worktree is reported individually and does not stop the next one. Repository cache
reclamation has no local time budget. Caller cancellation stops the entire sweep and preserves
confirmed actions. Dry-run uses the same budget as execution.

## Automatic capacity maintenance

Only adding a physical checkout triggers automatic maintenance. Both `created` (new branch)
and `resumed` (existing branch) add a checkout. After optional preparation, Go `worktree.Ensure`
synchronously applies the same clone-local retention tiers as explicit cleanup. `reused` skips
maintenance even with `--prepare` and omits the maintenance report and timing. The source
checkout, ensured checkout and invoking directory are protected, including their environments.
Maintenance only affects the selected clone. If all registered linked checkouts fit inside
`max_prepared`, automatic maintenance returns after reading the Git inventory. Explicit cleanup
still checks protections and stale registrations. Releasing only Bins leaves Git topology unchanged.

Creation and preparation release their leases before maintenance acquires the topology lease.
A busy lifecycle lock skips maintenance immediately. The command's `--timeout` bounds creation and
preparation together, then applies independently to each worktree during maintenance.
Automatic maintenance has a separate five-second budget for the whole sweep. On expiry,
the command warns and keeps confirmed actions. A Depot release interrupted between entries
keeps its recovery journal. An already started Git removal retains its original timeout and
can finish beyond the sweep budget. Caller cancellation still applies. Run
`repocli worktree clean --repo <repository>` to continue. No background task is created.

When maintenance runs, the ensure report includes `maintenance`, its actions and errors, plus a maintenance cost phase.
Maintenance failure adds warning diagnostics without changing confirmed checkout or preparation
results. Soft limits can remain exceeded when older candidates are protected or cannot be cleaned;
creation does not fail merely because capacity maintenance is incomplete.

For retention actions, `remove_worktree` and `release_environment` report `durationSeconds` from the start of the action’s eligibility checks through its recorded outcome. The enclosing maintenance phase also includes checkout and environment inventory.
