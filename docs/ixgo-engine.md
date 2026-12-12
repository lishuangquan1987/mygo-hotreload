# 解释器引擎（ixgo）：可行性结论与实现计划

目标：把「改一行 `.go` → 看到新界面」从 5–6.6 秒压到 100 ms 级，且像素与真机一致、状态不丢。

这条路的核心想法是：**只解释 app 自己的 view 代码，ui/ant 保持编译态并被解释器当普通包调用**。渲染、布局、字体仍走原生引擎，所以像素不会变。

---

## 0. 结论（2026-12-12 更新，已做到底）

**能跑通，但代价不可接受。** 真实 app 代码已经验证到像素级：

| 实验 | 结果 |
|---|---|
| 解释 `samples/button.Basic`（真实示例页） | **1.98 s**，PNG 与编译版**逐字节相同**（sha1 `30ea721f`，11 265 B） |
| 1 / 4 / 8 / 12 个示例包 | 1.98 / 3.26 / 4.85 / 6.58 s（≈ **0.5 s/包**，线性） |
| 同一个进程连跑 3 次（同一脚本） | 2.75 / 2.73 / 2.79 s — **完全没有缓存** |
| 顶层 `gallery` 包 | 6.86 s 后 ixgo 内部 `Program.CreatePackage("main") was not called`（非类型错误，未定位） |

关键事实：**类型检查不是只在启动时做一次**。ixgo 每次 `RunFile` 都从 `main` 重新 typecheck 整棵 import 树，没有任何按包复用。所以“先跑起来，速度以后再优化”在这条路上没有可挖的余地——重载成本 = 装载成本 ≈ 7 s，还不如现在的 5–6.6 s 编译。

之前“5 行 view = 86–157 ms”是真的，但它证明的是**机制**，不是**规模**：解释成本随被解释代码量线性增长。

## 1. 已实测的事实（不是估计）

| 实验 | 命令/产物 | 结果 |
|---|---|---|
| 5 行 view，ui 原生 | `scripts/ixgo-spike` | `newContext` 3–4 ms；**装载+渲染 86–157 ms** |
| 真实示例页 `button.Basic` | `scripts/ixgo-spike` | **1.98 s**，出图**逐字节相同** |
| 装载随包数 | 1/4/8/12 包 | 1.98 / 3.26 / 4.85 / 6.58 s |
| 同进程重复装载 | `go run . 3` | **不加速**（2.75/2.73/2.79 s） |
| 顶层 gallery 包 | 同上 | 6.86 s 后 ixgo 内部 SSA 错误 |
| 像素保真 | 同 view 的编译版对照 | PNG **字节相同**（sha1 `48a60aa0`） |
| 真实 gallery View | 同上，换成 `app.NewGallery().View` | 7.0 s 后 `undefined: ui.Local` |
| 连 ui 一起解释 | 不注册 ui 绑定 | 32.2 s 后 ixgo 内部报 `Program.CreatePackage("main") was not called` |
| 原生绑定生成 | `qexp`，12 个包 | 3 054 行，单包 15–25 s，一次性 |

（yaegi v2 与 wasm 两条路线已排除，数据见 README「为什么不走解释器」。）

## 2. 挡路的是泛型，不是速度

`qexp` 在导出原生包时会明确跳过泛型：

```
skip typeparam func ui.Local[T any](e Element, key any, init func() T) *T
skip typeparam func ant.SelectOf[T comparable](...)
skip typeparam type ui.SelectItem[T any] struct{...}
```

而 app 的视图代码里：

| 泛型 API | 调用点 |
|---|---|
| `ui.Local(` | **296** |
| `ant.SelectOf(` | 1 |
| `ant.TableOf(` | 1 |
| `ui.FocusedValue(` / `ui.DragOver[` / `ui.Drop[` / `ui.Outline[` | 0 |

`ui.Local` 是这套框架的**状态原语**（类似 React 的 `useState`），296 处意味着它不是边角料，而是主干。

ixgo 本身支持泛型（它自己的 VM 能执行），**限制只在“从原生包导入泛型符号”这一步**：符号表是 `reflect` 值表，泛型函数没有单一的具体类型可供注册。

## 3. 单态化 shim：已实现并跑通

`scripts/ixgo-spike/shim/` 是一个可用的小工具，它做了三件事（都不碰目标项目）：

1. 用 `go/types` 扫出视图代码里所有**原生包的泛型实例化**；
2. 生成 `uishim` 原生包：泛型函数 → 具体类型的包装函数，泛型类型 → 类型别名；
3. 把项目源码复制一份并改写（`ui.Local(…)` → `uishim.LocalNN(…)`、`ui.Selection[int]` → `uishim.AliasNN`），解释器读这份副本。

实测结果：

```
sites: 308 · 20 func types · 2 type aliases · 3 app-local skipped
```

`ui.Local` 的 296 处调用全部被消解，`ui.Selection[int|string]` 用别名解决。**机制是有效的**——卡住的是规模（见第 0 节）和“本地类型参数”（第 3.1 节）。

### 3.1 唯一无法 shim 的形态：本地类型参数

`samples/selectdemo` 用 `ant.SelectOf[T]` / `ant.SelectItem[T]`，`samples/table` 用 `ant.TableRow[T]`，其中 `T` 是**app 自己定义的类型**（`selectdemo.env`、`table.user`）。原生 shim 在另一个模块里，无法命名它；解释侧也无法实例化原生泛型。这三处（共 3 个 T、2 个示例页）是这条路的硬边界。

### 3.2 原设计（保留备查）

不引入解释器，也不改 app 源码，而是**在绑定层把泛型实例化**：

```
app 源码:                    ui.Local(c, "q", func() string { return "" })
                             └────── T = string ──────┘

生成的 shim 包:              package uishim
                             func LocalString(c *ui.Context, key any, init func() string) *string {
                                 return ui.Local[string](c, key, init)   // 编译态，泛型在原生侧展开
                             }

解释前重写（AST，仅内存）:    ui.Local(c, "q", fn)  →  uishim.LocalString(c, "q", fn)
```

要点：

1. **T 从哪来**：`go/types` 已经给出每个调用点的实参类型（`types.Info.Types`），所以重写是确定性的，不需要猜。
2. **只重写被解释的包**：app 自己的 `gallery`、`samples/*` 走改写；`ant`、`ui` 不动。
3. **shim 包自动生成**：每个 (泛型函数, 具体类型) 组合生成一个普通函数，类型集合来自上一步的扫描结果。296 处调用大概产生 10–30 个具体类型组合。
4. **改写方式**：沿用现有的 `-overlay` 机制——把改写后的源码写进 `.mygopreview/`，解释器读它，磁盘上的文件不动。

### 为什么这个解法是安全的

- 语义等价：shim 只是把 `ui.Local[T]` 的实例化从“解释器做”搬到“编译器做”，调用的是同一份代码。
- 失败可见：某个调用点的 T 无法表达（比如涉及未导出类型）时，生成器**明确报错并回退编译引擎**，不会静默画错。
- 可增量：shim 只在绑定生成时产出，view 每次改动只重新解释 view。

## 4. 状态与交互（设计已完成，未验证）

**状态**：不重启进程是这条路最大的红利。做法是：
- 解释器里 `NewGallery()` 只调用一次，`*Gallery` 实例留在 VM 的全局帧里；
- 改代码后**在同一个 Context 里重新定义 `View` 方法**（gomacro 已实测：重定义 <1 ms；ixgo 需验证）；
- 宿主持有 tester，重新取一次 `View` 函数指针并重绘即可，状态自然保留。

若 ixgo 不支持同一 Context 内重定义，退路是“新 Context + 序列化状态”（即现有 `SaveState/LoadState`），但那就退回 0.7 s 那一档。

**交互**：几乎免费。tester 与渲染树都是原生对象，输入事件走 `hostlib` → tester → 控件 → 回调；回调是解释执行的闭包，只要把「所有进入 VM 的调用」用一把互斥锁串起来即可（ixgo 的 Context 不是并发安全的）。

## 5. 实施顺序与工作量

| # | 任务 | 产出 | 估时 |
|---|---|---|---|
| 1 | 单态化 shim 生成器（扫 `types.Info` → 生成 shim 包 → AST 改写 → overlay） | 能让 `gallery` 在解释器里装载成功 | 3–5 天 |
| 2 | 宿主接入 `hostlib`（`SetView` + 重载路径 + 互斥） | 浏览器里出现真界面，改一行 ~100 ms | 2–3 天 |
| 3 | 状态保留（同 Context 重定义 / 回退到 SaveState） | 改代码不丢状态 | 1–2 天 |
| 4 | 交互回归（`scripts/verify-browser.mjs` 跑通） | 与现在同等的交互验收 | 1 天 |
| 5 | 绑定缓存与失效（依赖升级后自动重生成） | 工程化收尾 | 1–2 天 |

合计 **8–13 人日**。判据：第 1 项做完后，真实 `gallery` 的装载时间要 **<2 s**；第 2 项做完后，改一行到出图要 **<300 ms**。任一项不达标就停，不要往里投第 3 项以后的工作。

## 6. 风险清单

| 风险 | 影响 | 缓解 |
|---|---|---|
| ixgo API 自述 **experimental**，无稳定承诺 | 升级即破坏 | 绑定与驱动隔离在一个包里，锁死版本 |
| 泛型覆盖面继续扩大（新组件库） | 每次新增都要重新生成 shim | 生成器自动化；CI 里跑一次“能否装载” |
| 解释执行的语义差异（闭包捕获、defer、并发） | 界面偶发不对且难查 | 保留“编译引擎”作为对照与回退；像素 diff 纳入验收 |
| 绑定表随 mygo 升级失效 | 预览打不开 | 绑定到 mygo 版本号，升级时自动重生成并跑冒烟 |

## 7. 现在该怎么用这份结论

- **不要**现在就把解释器接进主流程。现有三档（文字 0.7 s / 样式 31 ms / 代码 5–6.6 s）已经可用。
- 想做“代码级热重载”时，从第 1 项开始，先只做 `ui.Local` 一个 API，验证能装 `gallery`、能量出 <2 s；再谈接入。
- 这份文档与 `scripts/ixgo-spike/` 是那次判断的全部依据，可直接复现。
