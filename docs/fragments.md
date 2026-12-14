# Fragment

RepoKit 从同一次 Diff 捕获前后源码、版本和 patch。调用方可先选择 Change，再按源码归属拆分编辑。

## 从 diff 到 Fragment

拆分只读取已捕获的源码和 patch，不要求构建 CodeGraph。增加行在新侧源码定位，删除行在旧侧定位，
重命名保留两侧路径。Fragment 的源码元素使用 RepoKit 自己的类型，包含 function、method、class、
struct、interface、import 等；无法识别的内容保留为 unknown。

同一归属下的编辑可以合成一个 Fragment。连续替换保留为一个补丁，即使涉及多个声明或两侧类型不同，
也不按同名猜测跨版本身份。`Counts()` 返回前后两侧的元素数量 map，例如 `after["class"]=1`、`after["method"]=2`；不存在的类型为 0。
一个 Fragment 可涉及多类元素，`f.Counts().Only(repokit.ElementImport)` 可判断是否仅涉及导入。
源码元素范围用于描述归属，实际变更行范围由 patch 决定。

每条编辑恰好属于一个 Fragment。拆分后比较编辑坐标与内容，校验没有遗漏或重复。
Fragment 身份由路径、版本、源码范围和 patch 派生；没有图也能保持身份稳定。

## Change 的文件标签

Diff 的每个 Change 通过 Tags 保存文件分类，JSON 字段为 tags。
类型复用 CodeGraph 的开放式 Tag，DocumentTags 合并文件格式分类和直接路径规则（默认 BuiltinTagRules），无分类时返回 unknown。
分类使用 Change.Path()：新增、修改和重命名使用新路径，删除使用旧路径。
同一路径的内容变化不改变标签；二进制或捕获内容缺失不影响分类，解析失败也不会把标签变成缺口。

Diff 通过 CodeGraph 的 TagMatcher.DocumentTags 完成分类，不为分类解析源码或构图。调用方可通过 DiffRequest.TagRules 替换规则；
nil 使用内置集合，显式空集合仅关闭路径规则，仍保留格式分类和 unknown 回退。Gitlink 不应用格式分类。追加自定义规则可使用：

```go
rules := append(codegraph.BuiltinTagRules(), codegraph.TagRule{
    Name: "test", Pattern: `(^|/)tests?(/|$)`,
})
changes, err := repokit.Diff(ctx, repokit.DiffRequest{
    Repository: root, TagRules: rules,
})
```

规则在捕获时固定，多条规则累加，标签去重排序。选择和拆分保留原始 Change 标签。

## 使用方式

`repocli diff --base main --fragments` 显示每个文件的编辑归属，`--json` 返回结构化结果。

```go
diff, err := repokit.Diff(ctx, repokit.DiffRequest{Repository: root})
if err != nil { return err }
report, err := repokit.SplitDiff(ctx, diff.Select("src/main.go"))
if err != nil { return err }
for _, f := range report.Fragments {
    fmt.Println(f.ID, f.Path, f.Counts())
}
```

`Select()` 的空选择得到零个变更。`SplitDiff` 沿用捕获的源码、前后版本与诊断，
拆分时的语法缺口保存在 Fragment.Gaps，同时将报告标为不完整。单个 Change 可以直接调用
`SplitChange`。调用方可通过 `ValidateFragmentEdits` 核对原始 patch 和片段集合的编辑覆盖。
