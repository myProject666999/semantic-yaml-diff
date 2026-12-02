# yamldiff —— YAML 子集的语义差异与注释保留合并

`yamldiff` 从零实现了三部分，并让它们对同一份数据给出彼此一致的结论：

1. **解析器**：只支持任务约定的 YAML 子集，带精确行列号的错误；
2. **语义差异（Diff）**：按 YAML 1.2 核心规则判定标量类型，按两层规则匹配列表条目，
   输出 `Change` 列表（路径、种类、旧值、新值）；
3. **注释保留合并（Apply）**：以新文档为骨架，用与 Diff **完全相同的匹配逻辑**
   把旧文档注释按节点身份搬运到新文档。

只使用 Go 标准库。模块 `semantic-yaml-diff`，包 `yamldiff`，命令入口 `cmd/yamldiff`。

## 一个例子

旧清单里 `containers` 是 `web`（端口写成 `080`）在前、`sidecar` 在后，每个条目上方有说明注释；
新版本把 `sidecar` 挪到前面、端口规范写成 `80`。

```bash
$ yamldiff testdata/containers-old.yaml testdata/containers-new.yaml
移动 [move] containers[name=sidecar]: index 1 -> 0
$ echo $?
1
```

- `080` 与 `80` 按十进制整数语义相等（前导零不按八进制），**不报告变更**；
- 顺序变化按键 `name` 匹配 + 最长公共子序列判定，只报告一次**移动**；
- 行级 diff 会产生的“两段整删整增、注释丢失”不会发生。

把带注释的旧文件与“重新生成、没有注释”的新文件合并：

```bash
$ yamldiff apply testdata/containers-old.yaml testdata/containers-new-stripped.yaml
# 部署清单（旧版本）
containers:
  # sidecar 日志采集容器
  - name: sidecar
    port: 8080
    image: fluentd:1
  # web 主服务，端口按旧写法 080
  - name: web
    port: 80
    image: nginx:1.25
```

条目移动时，紧贴条目的注释随身份一起移动；输出的结构、键序、列表顺序与标量写法（`80`）全部以新文档为准。

## 构建与测试

需要 Go 1.27（`go.mod` 声明 `go 1.27`），无第三方依赖、无需联网：

```bash
go build ./...                 # 编译全部包
go build -o yamldiff ./cmd/yamldiff   # 生成命令行入口
go test ./...                  # 离线测试
go test -race ./...            # 含竞态检测
go vet ./... && gofmt -l .     # 静态检查与格式检查（应无输出）
```

测试全部离线：表驱动的标量/解析/差异测试、题目给出的全部 LCS 与 ports/重复键例子、
Apply 三路径自洽测试，以及 500 组带/不带注释的随机变异对拍（固定种子）。
`cmd/yamldiff` 的测试还会用本机 Go 工具链真正编译出二进制，用一个口令字面量
扫描整个标准输出与标准错误，确认敏感值不泄露。

## 命令行用法

```
yamldiff [diff] [选项] <old.yaml> <new.yaml>
yamldiff apply [选项] <old.yaml> <new.yaml> [out.yaml]
```

### diff（默认子命令）

读入两个文件，**每行打印一项变化**。

退出码：

| 退出码 | 含义 |
| --- | --- |
| `0` | 没有差异 |
| `1` | 有差异（变化已打印） |
| `2` | 用法错误或输入出错（读文件、解析失败等） |

选项：

- `--key <pattern>=<field>`：为路径模式匹配的列表配置匹配键（可重复，先匹配先得）。
  模式是忽略下标的点分路径，`*` 匹配任意一段；不带点的模式也匹配最后一段。
  默认所有列表都用字段 `name` 匹配。
  例：`--key spec.ports=containerPort` 表示 `spec.ports` 列表按 `containerPort` 识别条目。
- `--json`：把变化列表输出为 JSON 数组（值已脱敏、不转义 `<>`）。
- `-h, --help`：帮助。

输出行格式（同时包含中文种类、稳定英文种类词、规范路径与细节，便于人和脚本消费）：

```
<中文种类> [<english-kind>] <path>[: <旧值> -> <新值> | : index <old> -> <new>]
```

例如：

```
变更 [change] spec.ports[name=metrics].containerPort: 9090 -> 9091
新增 [add] spec.ports[name=admin]
删除 [delete] items[1]
移动 [move]  containers[name=sidecar]: index 1 -> 0
```

新增/删除的是标量叶子时会附带值；新增/删除的是映射或序列条目时只给路径（完整节点可经库 API 取得）。

键值重复导致回退下标比较时，会向 **stderr** 打印一条 `warning [key-fallback] ...`，
不改变退出码（详见[警告](#警告列表)）。

### apply（注释保留合并）

```bash
yamldiff apply old.yaml new.yaml                 # 合并结果写到 stdout
yamldiff apply old.yaml new.yaml merged.yaml      # 原子写入 merged.yaml
yamldiff apply --key spec.ports=containerPort old.yaml new.yaml out.yaml
```

- 输出以**新文档的结构、键序、列表顺序和标量写法**为骨架（直接保留新源文行），
  把旧文档注释按节点身份搬运过去。
- 写文件模式采用“先解析、先在内存中生成、再写临时文件并 `rename`”的原子流程：
  **任一输入解析失败时不会创建输出文件；若 `out.yaml` 已存在，原文件保持不动**
  （测试 `TestApplyFileParseFailureKeepsOldOutput` 覆盖）。

## 库 API

```go
import "semantic-yaml-diff/yamldiff"

// 解析（错误为 *yamldiff.ParseError，含 Line/Column/Reason，不含源文本）
docOld, err := yamldiff.Parse(oldBytes)
docNew, err := yamldiff.ReadFile("new.yaml")

// 差异：changes + warnings
changes, warnings, err := yamldiff.DiffDetailed(docOld, docNew,
    yamldiff.WithKeyRules(yamldiff.KeyRule{Pattern: "spec.ports", Key: "containerPort"}))
// 只要 Change 列表：changes, err := yamldiff.Diff(docOld, docNew, opts...)
// 直接传文本：changes, warnings, err := yamldiff.DiffText(oldText, newText, opts...)

for _, c := range changes {
    _ = c.Kind       // yamldiff.KindAdd / KindDelete / KindChange / KindMove
    _ = c.Path       // 规范路径，如 spec.containers[name=web].image
    _ = c.Old        // *Node（新增时为 nil）
    _ = c.New        // *Node（删除时为 nil）
    _ = c.OldIndex   // 移动时的旧下标
    _ = c.NewIndex   // 移动时的新下标
    _ = c.Sensitive  // 路径是否经过敏感键
    fmt.Println(yamldiff.FormatChange(c)) // 脱敏后的一行文本
}
for _, w := range warnings { fmt.Fprintln(os.Stderr, yamldiff.FormatWarning(w)) }

// 合并：返回合并后的 YAML 文本
merged, err := yamldiff.ApplyText(oldText, newText, opts...)
// 或基于已解析文档：Apply(oldDoc, newDoc, opts...)
// 或文件 + 原子输出：ApplyFile("old.yaml", "new.yaml", "out.yaml", opts...)
```

`Change` 的 JSON DTO 由 `Change.ToJSON()` / `MarshalChangesJSON` 提供，敏感值同样为 `<redacted>`。

## 支持的 YAML 子集

- 块映射（`key: value`，键可以是普通标量或单/双引号标量）；
- 块序列（`- item`；条目可以是标量、流式集合或映射；`- name: web` 这种
  首键与 `-` 同行、后续键按首键列对齐的写法，以及 `-` 与父键同缩进的写法都支持）；
- 普通标量、单引号标量（`''` 转义）、双引号标量（`\n \t \" \\ \uXXXX` 等转义）；
- **单行**流式序列 `[a, b, ...]` 与流式映射 `{x: 1, "y": two}`（支持嵌套、尾逗号）；
- `#` 注释：整行注释与行尾注释（`#` 前必须是行首或空白；引号内的 `#` 是普通字符）。

流式与块写法语义等价：`[a, b]` 与两行块序列相等，`{x: 1}` 与对应块映射相等，
键是否加引号不影响键身份。

**不在范围内**，遇到时返回带 1-based 行号、列号的 `*ParseError`，且错误信息不回显源文本：

| 特性 | Reason 码 | 定位示例 |
| --- | --- | --- |
| 锚点 `&name` | `anchor-unsupported` | `a:\n  - &x` → 第 2 行第 5 列（`&`） |
| 别名 `*name` | `alias-unsupported` | `a: *foo` → 第 1 行第 4 列 |
| 标签 `!tag` / `!!str` | `tag-unsupported` | `a: !!str 1` → 第 1 行第 4 列 |
| 多文档 `---` / `...` | `multi-document` | 标记起始列 |
| 块标量 `|` / `>`（含 `-`/`+`/缩进指示） | `block-scalar-unsupported` | 指示符位置 |
| 未闭合引号/流式集合、错误缩进等 | 各自 reason | 出错位置 |

列号按字节计、从 1 开始。CLI 对解析错误一律退出码 `2`，并把 `ParseError.Error()` 打到 stderr。

## 标量类型规则（YAML 1.2 核心规则）

| 写法 | 判定 | 相等性 |
| --- | --- | --- |
| `true`/`True`/`TRUE`，`false`/`False`/`FALSE` | 布尔 | 同值相等 |
| `yes`、`no`、`on`、`off` | **字符串**（不是布尔） | 按字符串 |
| `~`、`null`/`Null`/`NULL`、空值（`key:` 后无内容） | 空值 | 三者互相相等 |
| 十进制 `[+-]?[0-9]+`（含前导零，**前导零按十进制读**） | 整数 | `080 == 80`、`010 == 10`（不是八进制 8） |
| `0o`/`0O` 八进制 | 整数 | `0o17 == 15` |
| `0x`/`0X` 十六进制 | 整数（任意精度） | `0x1F == 31` |
| 含小数点或指数（`1.0`、`1e3`、`.inf`、`.nan`） | 浮点 | 与整数**类型不同**：`1 != 1.0` |
| 带引号（`"1"`、`'1'`、`"true"`） | **一律字符串** | `"1" != 裸写的 `1` |

映射的键顺序不影响相等；键的相等同样走上述标量语义，且类型参与身份：
数字键 `8080`（整数）与字符串键 `"8080"` 是两个不同的键。

变化在叶子标量处报告；`1 → 1.0`、`"1" → 1` 都会报告 `变更`。
文本输出默认显示标量的**源写法**（`Raw`），因此真实变化里能直接看到拼写/类型差异；
而语义相等的 `080/80`、`0x1F/31` 根本不会产生变化。

## 路径写法

- 普通键：`spec.containers[name=web].image`；
- 键名含 `.`、`[`、`]` 或空白（以及其他非简单字符）时用方括号引号形式：
  `['a.b']`、`['my key']`、`spec['x.y']`；
- 按键匹配的列表条目：`[<键字段>=<键值>]`，如 `ports[name=metrics]`、
  自定义规则下的 `spec.ports[containerPort=9090]`；键值含特殊字符时加单引号；
- 无法按键匹配、退回下标比较的条目：`[2]`，如 `items[1]`；
- 移动条目内部字段的路径使用键写法，不随下标变化：
  `containers[name=sidecar].image`。

路径在遍历时由 `Path` 段构造，Diff 与 Apply 共用同一套路径与匹配代码。

## 列表匹配的两层规则

对每个列表（路径由容器的点分键路径决定，下标段忽略；`--key` 规则按模式选择键字段，
未命中规则时用默认 `name`）：

**第一层：资格判定（旧、新两个列表各自独立判定）。** 只有当某个列表的

1. 全部条目都是映射；
2. 每个映射都带有该键；
3. 该键的值是标量；
4. 列表内该键值按标量语义互不重复（`8080` 与 `"8080"` 视为不同键）；

才对**这一对列表**按键匹配。任一条件不满足，这一个列表整体退回按下标位置比较
（同下标递归比较，尾部多出来的按下标新增/删除）；其他列表不受影响。

**第二层：按键对齐 + LCS 判定移动。** 按键配对后，把“按新顺序排列的旧下标序列”
求最长严格递增子序列（LCS/LIS）作为保留子序列；不在保留子序列里的已配对条目才报告 `移动`。
保留子序列有多种取法时，取**旧下标序列字典序最小**的那一个（用 DP `f[i]` + 贪心重构实现）。

题目给出的全部序列结论（默认键为 `name`、条目为 `{name: 字母}` 时）：

| 旧序 → 新序 | 保留（不移动） | 报告移动 |
| --- | --- | --- |
| `abcd` → `bcda` | `b,c,d` | `a` |
| `abcd` → `cabd` | `a,b,d` | `c` |
| `ab` → `ba` | `a`（旧下标序列 `[0]` < `[1]`） | `b` |
| `abcde` → `edcba` | `a` | `b,c,d,e` |
| `abcdef` → `fabcde` | `a,b,c,d,e` | `f` |

移动同时伴有内部字段修改时，移动与内部变更**各报告一次**
（例如 `containers[name=sidecar]` 一条 `移动`，加上 `containers[name=sidecar].replicas`
一条 `变更`）。

两个具体例子的结论由测试固定：

- `spec.ports`：`http/metrics` 两条目，新文档把 `metrics.containerPort` `9090→9091`
  并在末尾新增 `name=admin` → 恰好两项
  `spec.ports[name=metrics].containerPort` 变更 与 `spec.ports[name=admin]` 新增，
  **没有任何移动**；
- 旧列表两个 `name: db`（键值重复）、新列表一个 → 该列表整体退回下标：
  `items[0]` 内部变化照常报告，`items[1]` 删除，并产生一条 `key-fallback` 警告；
  同一文档里其他满足条件的列表仍按键匹配。

> 说明：LCS 的字典序平局规则是“相对于当前比较方向的旧侧下标”定义的，因此
> `Diff(old,new)` 与 `Diff(new,old)` 中被判定为移动的端点可能不同
> （`ab→ba` 移动 `b`，反向 `ba→ab` 移动 `a`），这正是题目平局规则的固有方向语义；
> 新增/删除在反向时互换，变更路径与值对应。自洽性要求的是同一方向下
> `Diff(old, Apply(old,new))` 与 `Diff(old,new)` 一致（见下）。

映射本身出现重复键不在题目规定的列表规则内；解析器接受这种输入，`alignMap`
在任一侧存在重复键身份时改为按出现顺序配对，因此相同文档与自身 Diff 仍为空、
Apply 仍字节一致。根节点为标量文档时，其上方/行尾注释同样按新文档优先规则搬运。

## 注释合并模型（Apply）

注释在解析阶段被分成三类，附着到具体节点/容器：

1. **紧贴节点上一行的注释**：连续注释行块的最后一行与节点锚点行相邻（中间无空行）
   → 属于该节点。映射键行上的归 `Entry.Lead`；序列 `-` 行上的归序列条目 `Node.Lead`
   （`- name: x` 这种行的行尾注释也归该条目）。
2. **同一行末尾的注释**：`key: value # ...` 或 `- item # ...` → `Entry.Trail` / `Node.Trail`。
3. **隔着空行的注释块（gap）**：不构成任何节点的紧贴前导时，属于所在容器，
   记录它在旧容器中的“前一个兄弟”锚点 `AnchorIndex`（容器开头为 `-1`）。

Apply 的搬运规则（`yamldiff/apply.go`，匹配全部调用 `match.go` 的 `alignMap/alignSeq`，
与 Diff 同一份代码）：

- 输出骨架 = **新文档的原始行**，结构/键序/列表顺序/标量写法完全以新为准；
- 映射条目按语义键配对、列表条目按与 Diff 相同的两层规则配对
  （键匹配或下标回退），得到旧节点→新节点的身份对应；
- 旧节点的上方注释：若新节点没有上方注释则插入到新锚点行之前（缩进对齐新列）；
  新节点已有上方注释时**以新为准**，旧的不搬；
- 行尾注释同理：新行没有行尾注释才把旧注释追加到新行；两边都有时各自以新为准
  （上方与行尾两类独立判定）；
- 被删除节点的注释不进入骨架，自然丢弃；新增节点只保留新源文自带的注释；
- gap 注释按旧锚点兄弟映射到新兄弟，插入到该新兄弟整块源码之后；
  若锚点兄弟已被删除，则沿旧兄弟顺序向前顺延到**最近的仍存在的前一个兄弟**；
  一个都没有时放到容器开头；
- 插入前做同位置同文本去重，避免新文档已保留的注释被重复插入；
- 行尾风格（LF/CRLF）与文件末尾换行随新源文保留；`Apply(old,old)` 走快速路径
  直接返回原始字节，保证逐字节相同。

### 为什么按节点身份而不是按行号偏移

题目要求优先采用“按节点身份搬运”，本实现正是如此。另一种做法是解析后把旧注释的
行号加上“新旧行号差”来推算新位置；它在以下输入上会出错（文档化其失效情形）：

1. **条目被移动**：旧文件中 `sidecar` 在第 7–9 行、`web` 在第 3–5 行，
   新文件把 `sidecar` 移到最前。按行号偏移只能整体平移行号，无法让
   “第 6 行的 sidecar 注释”落到新文件 sidecar 条目上方；偏移后它会压到 `web`
   或 `containers:` 键附近，张冠李戴。身份法按 `name=sidecar` 配对，注释随条目走。
2. **节点上方插入了新键/新行，行号整体后移**：旧文件
   ```yaml
   spec:
     ports:
       - name: http   # 旧注释在第 4 行
   ```
   新文件在 `spec:` 与 `ports:` 之间插入若干行（或在列表前面插入新条目），
   旧注释的绝对行号失效；若只做固定偏移，插入行数与注释所在层级不一致时会错位
   （例如插入的是多行嵌套块，偏移量不等于新增物理行数对所有后续行都成立的假设）。
   身份法把注释挂在 `ports[name=http]` 这个节点上，与行号无关。
3. **删除中间条目导致后续行号前移**：偏移推算需要逐段维护差异，任何一处
   增删/移动都会让单一偏移量错误；身份法通过配对与 LCS 天然处理。
4. **标量写法变化引起的行内容变化**（`080`→`80` 不改变行数尚可，但
   `080`→`0x50` 或多行结构调整同理）不应影响注释归属；行号法把“行”当身份，
   语义法把“节点”当身份。

本仓库的测试对上述移动/插入/删除场景都有断言（`apply_test.go`）。

### 第三条路径：自洽要求（已由测试固定）

对任意两份输入，本实现保证并由 `TestApplyTransportsCommentsWithMovedIdentity`、
`TestApplySelfConsistencyRandomPairs`（300 组）与
`TestApplySelfConsistencyRandomCommentPairs`（200 组带注释随机对）验证：

1. `Apply(old,new)` 的文本重新解析后，与新文档 `Diff` 为空；
2. 同一方向下 `Diff(old, Apply(old,new))` 打印的变化行与 `Diff(old,new)` 完全相同；
3. `Diff(old,old)` 为空，且 `Apply(old,old)` 与旧文档**逐字节相同**。

CLI 层也可用文件复现：`yamldiff apply old new merged.yaml && yamldiff merged.yaml new`
退出码为 0，`yamldiff old merged.yaml` 与 `yamldiff old new` 输出逐行一致。

## 敏感值脱敏

键名按 **忽略大小写并去掉 `-` 与 `_`** 后等于
`password`、`secret`、`token`、`apikey`、`privatekey`
（即 `apiKey`、`API_KEY`、`api-key`、`PRIVATE_KEY` 等都命中）的，
其值在 `Change` 的文本输出、JSON DTO 以及任何错误信息中一律写成 `<redacted>`；
变更时旧侧与新侧都是 `<redacted>`，不输出长度、前缀或哈希等任何可推断内容。
脱敏在格式化层按 Change 的路径标记执行；容器级 Change 只输出 `<map:N>`/`<seq:N>`
摘要，不会转储可能含敏感后代的节点。

测试 `TestCLISecretLiteralAbsentFromStdoutAndStderr` 与
`TestCompiledBinaryEndToEnd` 使用口令字面量
`Zz-secret-literal-7f3a9c2e-pw`，分别在进程内 `run` 的两个 buffer 与
**真正编译出的二进制**上扫描 stdout+stderr，断言该字面量一次都不出现。

## 警告列表

键值重复等原因导致“按键匹配 → 下标比较”回退时，`DiffDetailed` 返回的
`[]Warning` 中会有一条 `Code="key-fallback"` 的警告（含路径、原因与行列）。
CLI 把警告打到 **stderr**，**不影响退出码**（有变化仍是 `1`，无变化仍是 `0`）。
普通标量列表或缺少配置键的映射列表本来就只能按下标比较，属于正常模式，不产生警告；
只有“条目都是映射、都带该键、值都是标量，唯独键值重复”这一歧义情形会警告
（对应题目中“是否给警告待确认、倾向另给警告列表且不改退出码”的决定）。
库调用方可以忽略警告，也可以据此提示用户。

## 项目结构

```
go.mod                      module semantic-yaml-diff (go 1.27, 无依赖)
README.md                   本文档
yamldiff/
  scalar.go                 YAML 1.2 核心标量解析/相等/敏感键归一化
  node.go                   Document/Node/Entry/Comment/GapGroup/ParseError
  parse.go                  行词法、块映射/块序列递归下降、注释附着入口
  flow.go                   单行流式序列/映射解析
  comments.go               注释分类与容器 gap 锚定
  path.go                   规范路径构造与转义
  match.go                  KeyRule/选项、map 对齐、seq 两层匹配、资格判定、
                            字典序最小 LCS（Diff 与 Apply 共用）
  diff.go                   Change/Kind/Warning、Diff/DiffDetailed/DiffText、遍历
  format.go                 文本行格式化、脱敏、JSON DTO
  apply.go                  Apply/ApplyText/ApplyFile、注释搬运计划与源行拼接、原子写
  *_test.go                 离线测试（含随机自洽对拍与 CLI 二进制端到端）
cmd/yamldiff/
  main.go                   命令行入口（diff/apply、--key/--json、退出码）
  main_test.go              CLI 进程内测试 + 编译二进制端到端/口令扫描
testdata/                   题目各场景的离线样例 YAML
```

## 设计要点：三部分共用一套匹配

`Diff` 与 `Apply` 都调用 `match.go` 的 `alignMap` / `alignSeq`：
资格判定、键身份（含类型）、重复回退、LCS 平局选择只有这一份实现。
Apply 不重新发明匹配，只在对齐结果上收集“旧注释 → 新锚点”的编辑计划；
解析器产出的节点携带源行号与注释附着结果，Apply 直接以新源行为骨架做
插入/行尾追加，因此输出在语义上必然等于新文档，同时最大限度保留新文档原有排版。
