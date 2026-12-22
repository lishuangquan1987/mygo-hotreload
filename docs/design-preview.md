# mygo 设计期预览：两条方案的设计、实测与取舍

> 目标：对任意 mygo 项目，**改完代码立刻看到界面**，不用等每次 build 的长耗时；
> 形态参考 Slint / WPF / WinForms / Avalonia 的设计器，后续升级为 VSCode / Zed 插件。
>
> 本文是方案探索的结论。数据都是在本机实测（Windows 11 / Go 1.27.3，验收对象 `mygo-antdesign` Gallery：100 个控件页 / 353 个示例）。

---

## 0. 一句话结论

| 方案 | 是什么 | 改动→可见 | 保真度 | 可交互 | 结论 |
|---|---|---|---|---|---|
| **A. mygo-preview** | 把项目折进预览入口，`ui.Tester` 在内存里渲染真实界面，像素流到浏览器 | 同长文字 **0.4 s**；其它代码 **2.2 s** | **像素级**（就是真实控件） | **完整**（鼠标/键盘/滚轮/焦点） | **主方案**。两条延迟都从 3.2 s+ 压下来了，再往下是 Go 链接器的物理下限 |
| **B. mygo-frame** | 不编译，静态分析 View 调用树，翻译成带运行时的 HTML | **3–4 s 装载，之后 0 s**（纯静态站） | 结构级（文字匹配 81%，其余是运行时数据） | **有限但真实**：`ui.Local` 状态、`OnClick`、`if *x`、输入绑定、循环计数 | **辅助方案**。适合"秒开、能点、能看结构"；复杂控件的动态数据仍是占位 |

**推荐形态：A 为主，B 为辅，两者共用一套"项目→视图"发现逻辑。** 日常设计用 A；想在没编译环境、或只想扫一眼所有页面时用 B。IDE 插件（见 `ide-integration.md`）只接 A 的 `session.json` + HTTP 接口，B 作为可选的"静态站点"视图。

---

## 1. 问题定义

mygo 是静态编译的 Go 框架，界面代码就是 Go 代码。改一行 `.go` 想看到结果，传统路径是：

```
编辑 → go build（3–4 s 热缓存 / 38 s 冷缓存）→ 启动进程 → 开窗口
```

用户反馈的两个痛点：

1. **mygo-preview 改一个按钮上的文字要"好几秒"** —— 实测 3.2–3.9 s，而且那条"同长文字就地替换"的快路径根本没触发。
2. **mygo-frame 转出来的 HTML "太失真、不可交互"** —— `if *saved` 永远显示 then 分支，按钮点了没反应，Card / Collapse / Steps 内容为空。

下面分别给出根因、改法、实测。

---

## 2. 方案 A：mygo-preview（真实渲染）

### 2.1 架构（不变）

```
cmd/mygo-preview   找包 → 找 View → 生成入口（overlay）→ 构建 → 托管 → 监听
hostlib            预览宿主：ui.Tester 内存渲染 → RGBA/PNG → 浏览器；浏览器事件 → Tester 事件
```

- 目标项目**零改动**：生成物全在 `<项目>/.mygopreview/`，靠 `go build -overlay` + `-modfile` 生效。
- 宿主**版本无关**：`hostlib/host.go` 只依赖 `tester` 接口；mygo v0.x / v1.x 各有一份 driver，vendor 时按 `ui.NewTester` 的签名选。

### 2.2 重载语义（四档）

| 档位 | 触发条件 | 做法 | 实测 |
|---|---|---|---|
| 样式 | theme.json 变化 | 宿主原地重建视图树，信号不丢 | 31–56 ms |
| 设计值 | 唯一变化是**已改写的安全字面量**：字符串（任意长度）、整型/浮点数字面量、布尔字面量（直接实参、复合字面量值、赋值右值、返回值；常量上下文与 `len/cap/min/max/unsafe` 等需要编译期常量的调用不动） | 保存时比较前后两份源文件的词法流（跳过注释）：差异全在站点清单里 → 把新值表 `POST /api/values` 给运行中的宿主，宿主原地重建视图树（`host.Reload`），不编译不重启；该快路径在每轮昂贵的 setup 之前 | **约 0.1–0.3 s** 工具整轮（本机实测；宿主值更新 10–50 ms；Gallery 7919 站点，v1app 23 站点）；保存→可见还要加上文件系统事件到达工具的延迟（Windows 本机观测 0.3–0.6 s）。未命中快路径时准备只要约 0.1 s（发现结果按内容缓存），不能用宿主更新数字冒充端到端延迟 |
| 注释 | 只有注释/空白变化 | 词法流一致：记下快照，不重载 | 几毫秒，无网络调用 |
| 代码 | 其它任何改动 | 重编译、换进程；重编译前 dump 状态，新宿主启动时交还。编辑器扩展把**未保存缓冲**提前 `POST /api/buffer`，工具在后台编到 `prebuild/` 缓存；保存命中缓存直接换宿主 | Gallery 改一个示例包：端到端 **7.5–8.3 s**，其中 `go build` 5.4–6.1 s、工具自身 1.6–1.9 s（分阶段计时见 2.6）；预编译命中：保存→新宿主可见 **0.7–2 s** |

**设计值热更新的实现（`cmd/mygo-preview/instrument.go` + `hostlib/values.go`）**

- 编译前对目标项目自己的包做一次 `go/types` 检查（模块自己的包按依赖层级从源码检查，模块外的包用 `go list -export` 的导出数据，结果按内容缓存，见 `listing.go`），把安全的字面量改写成 `host.PV*(key, 默认值)` 查询，每个包注入一个 `zz_preview_values.go` 帮助文件；全部走 `-overlay`，**不写目标项目文件**。
- 站点 key 是 `(文件, 词法 token 下标)` 的哈希，不是全局序号：改一个文件不会重排其它文件的站点，overlay 内容稳定，Go 构建缓存不会因无关编辑整体失效。
- 保存时先试设计值路径：把旧/新源文件各扫一遍词法流（忽略注释与空白），长度相同且差异都落在清单站点上、新字面量也通过类型/范围检查 → 合法热更新；否则退回下面的编译路径。不安全的站点（包级 `const/var`、`switch case` 常量、类型书写处的数组长度、dot-import 文件）不动，改动它们本来就会走编译。
- 宿主用原子值表 `atomic.Pointer[valueSnapshot]`：`applyValues` 合并后 `reload()`；`/api/values` 带 `epoch`，旧 epoch 幂等拒绝。虚值不跨进程，新宿主从重新编译的默认值出发。
- `init`/`main`、只求值一次的构造器（以及它们调用的函数）里的字面量不插桩：值表换值不会重新执行这些初始化表达式，修改这类字面量会走正常重编译，避免界面不变却报告“热更新成功”。
- **失败静默回退**：`/api/values` 出错、词法分析失败、类型检查拒绝（如包内暂有语法错误）都走原编译路径；改写后的构建若失败，会立即**不带改写再编译一次**，成功则保持纯编译直到源码再次变化。编译器真实诊断仍原样显示（`buildErr` + 旧宿主继续服务）。
- `-hotvalues=false` 关闭全部改写，用于对照构建/排查。

**编辑器预编译（`cmd/mygo-preview/prebuild.go` + 扩展 `prebuildUnsaved`）**

- 扩展监听 `onDidChangeTextDocument`/`onDidOpenTextDocument`，500 ms 防抖后把**磁盘内容不同的缓冲区** `POST` 到宿主 `/api/buffer`（转发到工具控制口）；保存时取消待发的 offer。
- 工具用独立 clone 的 `gen` 把缓冲覆盖在内存里（不写盘），在 `prebuild/` 下写自己的 overlay 并 `go build` 到 `prebuild/cache-<stamp>.exe`；`stamp` 是源码指纹（归一化行尾）。后台编译按源码代次 `preEpoch` 去重，构建中源码被保存/替换则丢弃结果；最多保留 4 份缓存并清理旧的。
- 保存路径看到缓存命中（stamp 一致）就直接安装缓存 exe，并把对应 manifest/overlay 交给运行中的宿主，之后的字面量热更新照常工作；缓存被消费即删除。未保存的错误构建不提示、不影响状态栏。
- 保存/停止时清理，`.mygopreview/` 之外的磁盘内容不变。

### 2.3 这轮修了什么（为什么"同长文字"以前要走 3.2 s）

实测 `保存`→`储存` 这种最典型的"改按钮文字"，以前**每次都退回重编译**。用 verbose 日志逐个定位到三个独立 bug，缺一个都不行：

1. **多重集 diff 不认重复词。** 旧实现比较"两个版本字符串字面量的多重集"。`保存` 在文件里出现 3 次，改 1 处后多重集只少 1 个，`removed` 为空 → 判定为"结构性改动"。而设计时最常见的恰恰是"文件里出现多次的标签"（一个 view 里、再在 `go:embed` 的源码副本里）。
   **改法**：按**位置**对齐两版字面量序列，要求恰好一个下标不同。镜像补丁本来就是"改所有命中"，所以一个位置变化就够了。
2. **出现次数上限 32 太低。** Gallery 把 353 个示例的源码 `go:embed` 进二进制，`保存` 出现 **51** 次、`删除` **56** 次，都触发上限回退重编译。
   **改法**：上限提到 4096，定位为"防失控扫描"的保险，而不是语义限制——改字面量本来就该改掉它所有出现。
3. **按 mtime 轮询看不见同长覆写。** NTFS 上对已有文件做同长度覆写，`LastWriteTime` 可能**不动**（元数据更新被推迟）。轮询器看不到，等下一次无关写盘才"发现"，表现为"改了没反应"。
   **改法**：改用 `fsnotify`（`ReadDirectoryChangesW` / inotify，内核级写事件），mtime 轮询仅作文件系统不支持事件时的兜底；`sourcesChanged()` 改为**比对内容**而不是时间戳。

### 2.4 这轮还压了什么（代码档 3.2 s → 2.3 s）

构建命令加 `-buildvcs=false -ldflags=-w`：

- `go build` 默认会把 VCS 信息戳进二进制，每次重编译要跑 **3 次 git**（`for-each-ref` / `log` / `cat-file`）；预览不是发布物，不需要。
- DWARF 对预览没用，`-w` 省掉它。

实测改一行后的重编译：2.85 s → **2.14 s**（-25%）；工具内测 3.2 s → **2.25 s**；冷启动 6.8 s → **5.4 s**。

### 2.5 剩下的 2.3 s 在哪

`go build` 热缓存下重编译 `samples/button` 及其依赖再链接 28 MB 的二进制。直接 `go build` 量到的下限：

| | 耗时 |
|---|---|
| 无改动重建 | 1.3 s |
| 改一个示例文件 | 2.1–2.9 s |
| 冷缓存全量 | 38.5 s |

其中链接不是大头（`-s -w` 对热构建无影响），**重编译被改动包依赖的包**才是。这就是"静态编译的 Go 改了代码必须重编译"的物理下限；要再往下只能走解释器，而那条路已实测关闭（见 `ixgo-engine.md`：真实 gallery 类型检查就要 7.5 s）。

### 2.6 编译之外的时间：分阶段计时

`重建完成` 这一行按阶段报时间（`MYGO_PREVIEW_VERBOSE=1` 再多一行子项明细）：

```
重建完成 7.7s（等待 30ms · 快照 263ms · 热值 254ms · 准备 75ms · 插桩 142ms · 编译 5.47s · 换进程 750ms · 宿主启动 105ms）
```

Gallery 改 `samples/button`（本机负载低时）端到端从 **18.3 s 降到 7.5–8.3 s**：`go build` 的 5.4–6.1 s 没变，压掉的是工具自己的 6.5 s → **1.6–1.9 s**。

| 阶段 | 以前 | 现在 | 做法 |
|---|---|---|---|
| 准备 setup | 0.6–1.4 s | 0.06–0.1 s | `go list -m` 按 go.mod/go.sum/preview.mod 的内容缓存；hostlib 戳每进程算一次；mygo 代次按 ui 目录最新 mtime 缓存；视图发现每个文件只读一次，解析树按内容缓存（`fileFacts`）；内容没变的文件不重写 |
| 插桩 instrument | 3.4 s（冷 15 s） | 0.14–0.47 s | `go list -deps -export` 每轮都要读几千个源文件（本机 3–10 s），改为按模块文件/工具链/构建标志/目录集合缓存（`listing.go`）；模块自己的包从源码检查，不再为它们编译导出数据；类型检查按“自身字节 + 依赖的 key”缓存、站点按“文件字节 + 一次性函数集合”缓存（`checkcache.go`）；输出内容不变不重写 |
| 换进程 | 1.5–1.8 s | 0.6–0.8 s | `-ldflags=-s -w` 让 exe 小 7%，首次启动更快；`waitSession` 20 ms 轮询 |
| 快照 / 热值判定 | 源码树读 3 次 | 各读一次（16 并发） | 比对、热值判定、stamp 共用同一份快照 |
| 空闲兜底 | 每 2 s 全量读盘 | stat 比较，有变化才读 | fsnotify 正常时兜底只比 mtime |

没压掉、也不该由本工具压的：`go build` 本身；新 exe 首次启动的 0.45–0.5 s（实时防护在扫描新生成的 exe，日志会提示一次，把 `.mygopreview` 与 `GOCACHE` 加入排除可消除）；Windows 文件事件本身的到达延迟（本机观测 0.3–0.6 s）。

踩过的坑：缓存的类型检查必须和这一轮共享同一批 `*types.Package`——go/types 比较的是类型**身份**不是名字，两轮各自导入 `mygo/style` 会让 `ant.Light().BgLayout` 与 `style.LightDark` 的参数“类型不同”，整个 `gallery` 包被跳过、站点凭空少 325 个。所以模块外每个包在 listing 的生命周期内只导入一次。

### 2.7 验收

```
python scripts/sh.py scripts/verify-compat.sh    # v0.x / v1.x 方法视图 / v1.x 函数视图，三套全过
python scripts/sh.py scripts/verify-interact.sh  # 一次点击只加一次、hover 重绘、空闲不刷帧、滚轮
node scripts/verify-browser.mjs --fresh          # 真浏览器 CDP：hover 变色、点击导航、滚轮、键盘
python scripts/verify-hotvalues.py               # 设计值热更新：文字/颜色/数字/注释/结构/报错保留/崩溃恢复
python scripts/verify-prebuild.py                # 未保存缓冲预编译 → 保存命中缓存 → 丢弃不重载
python scripts/bench_reload.py ../mygo-antdesign both
```

---

## 3. 方案 B：mygo-frame（静态线框 → 可交互的设计时渲染）

### 3.1 架构（这轮的变化）

```
go/types 载入 app 包（依赖保持编译态）
  → 找所有 func(*ui.Context)
  → 走调用树 → Node
  → Node 携带"活的"表达式（live.go 把状态/条件/处理器编译成 JS）
  → HTML + 页内运行时（runtimeJS，约 150 行）
```

关键决定：**不再把 HTML 当成一张静态截图，而是当成一个带状态的设计时渲染。** 这和 Slint / Avalonia 预览的工作方式一致——预览有初始状态，能响应用户操作，这样设计者才能判断"接线对不对"。

### 3.2 让它"可交互"：编译状态语言

统计 Gallery：`ui.Local(` **349 处**，`ant.OnClick(` 34 处，`if *x` 66 处。初始值几乎全是字面量（`""`、`false`、`0`、`true`、数字、`nil`），处理器几乎全是 `*x = 字面量` / `*x = !*x` / `*x++`。这是一个**很小的语言**，可以老老实实编译：

| Go 写法 | 编译成 | 运行时行为 |
|---|---|---|
| `saved := ui.Local(e, "k", func() bool { return false })` | 状态单元 `S.s_saved = false` | 页面持有状态对象 |
| `if *saved { … }` | `data-cond="S.s_saved"` | 只显示当前为真的分支 |
| `ant.OnClick(func() { *saved = true })` | `data-click="S.s_saved = true;"` | 点击后重算所有表达式 |
| `ui.Text(c, fmt.Sprintf("%d 次", *n))` | `data-text="…+S.s_n+…"` | 文字跟随状态 |
| `ant.TextInput(c, name, …)` | `data-bind="S.s_name"` | 输入写回单元（双向） |
| `for i := 0; i < n; i++` / `for range 切片` | `data-count` | 按次数展开，切片按 1 个样例展开 |

诚实规则**没有变**：编译不了的表达式仍是 `«表达式»` 占位，绝不发明运行时值；处理器里只看懂了一部分的语句（比如 `ant.Notify`），控件会标出"部分处理器未编译"，让人知道去看一眼。

### 3.3 让它"更逼真"：补齐组件族

逐页校验（`-check`：用 `ui.Tester` 真实渲染每个视图，对比可见文本）暴露的最大缺口是**"一组条目"型组件**完全没内容。这轮补的：

- `ant.Card`：标题 + 正文函数（位置不固定，按第一个 `func(){}` 字面量找）
- `ant.Paragraph`：文本
- `ant.Collapse` / `Steps` / `Tabs` / `Timeline`：按 `[]T{{Header:…, Content:…}}` 结构体切片、或 `[]T{ant.Step("…")}` 构造调用、或**先绑定到变量再传入**的切片（`items := …; ant.Steps(c, cur, items)`）逐条渲染

实测（`-check`，355 页）：

| | 匹配的真实文本 | 凭空发明的文本 |
|---|---|---|
| 之前 | 270 | 0 |
| 这轮 | **488**（+81%） | **0** |

剩下的差距属于**真正的运行时数据**（日历的 95 个日期数字、表格的数据行、主题色块），这是设计时渲染的固有边界，线框故意不编造。

### 3.4 验收

```
node scripts/verify-frame.mjs
```

真浏览器（无头 Edge + CDP）里：

- `button.Basic`：初始 `已保存` 隐藏 → 点击 → `*saved` 变 true → 分支显示
- `NotifyKeyDemo`：两次点击 → `*n == 2`
- `input.Basic`：输入 `hello frame` → 单元 `s_name` 变为该值

当前 356 页里 **66 页**有活的行为。

---

## 4. 与 `mygo dev` 的对比（同机同项目实测）

2026-12-13 在本机（Windows 11）对**同一个 Gallery 项目、同一个文件、同一个字面量**（`samples/button/demo.go` 的 `保存`→`储存`）实测的三条路径：

| 路径 | 保存→可看到新效果 | 机制 | 备注 |
|---|---|---|---|
| `mygo dev`（native 窗口） | **7.3 s** | go build + 换进程 + 开新窗口 | 第二次重建还撞上 Windows 文件锁（`rename … being used by another process`），5 s 白等、旧版继续跑 |
| `mygo dev -web`（wasm 浏览器） | **3.5 s**（首次 wasm 构建 21.2 s / 30.7 MB） | 重编 wasm + **刷新整页** | 页面所有状态丢失；状态保持是它的难点 |
| **mygo-preview** 同长文字 | **0.41 s** | 就地改写运行中进程镜像，不编译不重启 | 状态不丢、浏览器不刷新 |
| **mygo-preview** 其它代码 | **2.2 s** | go build + 换进程 | 编译失败旧画面继续服务，错误显示在页面横幅 |

结论：

- **两者底层都是 `go build` + 换进程**，改代码结构的延迟在同一个量级（Go 没有增量链接，这是物理下限）；dev 7.3 s 比 preview 2.2 s 慢，主要差在 dev 还要生成带完整 manifest/版本信息的 Dev 包、且轮询/settle 更慢。
- **拉开差距的是"不用换进程"的两条快路径**：同长文字 0.41 s vs dev 的 7.3 s（**18×**）；主题文件 ~65 ms vs dev 走重编译。
- **dev -web 的 3.5 s 看似居中，但页面整页刷新**，滚动位置、输入内容、展开状态全丢——对"边改边看"的破坏最大。
- **dev 独有的价值**：真窗口、真 GPU、完整 main()（单实例锁、托盘、bundle）。涉及窗口生命周期与系统集成的调试只有它能验。

所以定位是：**mygo dev 是"运行工具"，mygo-preview 是"设计工具"**，不是替代关系。设计期用 preview，验证真机行为用 dev。

（早期对 mygo dev 的源码级拆解与 A/B 数据见 `docs/analysis.html`；给 dev 提速的三处补丁在 `docs/mygo-dev-fast.patch`，与预览器本轮采用的优化同源。）

---

## 5. 两个方案怎么选

| 问题 | 答案 |
|---|---|
| 像素必须和真机一致（验收、截图基线、视觉走查） | **A**。它渲染的就是真实控件 |
| 正在设计布局、频繁改文字 | **A**，同长文字 0.4 s；改结构 2.3 s |
| 没有编译环境 / 想一次看完全部页面 / 要发给没装 Go 的人看 | **B**。纯静态站，`-serve` 起个文件服务器即可 |
| 想在浏览器里直接点着看交互逻辑对不对 | 两者都能；A 是真实控件的全套交互，B 是状态级别的交互 |
| 要做 IDE 插件 | **接 A**：`session.json` + HTTP 接口已就绪（`ide-integration.md`）。B 可作为插件里"静态站点"按钮 |

一句话：**A 负责"真"，B 负责"快和全"。**

---

## 6. 已关闭的路（别再试）

- **yaegi / wasm / ixgo 解释器**：全部实测过，结论在 `ixgo-engine.md`。一句话：解释 view + 原生绑定 ui/ant 时 5 行 view 是 86–157 ms 且像素逐字节相同，但真实 gallery 卡在泛型（`ui.Local` 296 处）与规模（类型检查就要 7.5 s，没有按包增量），比现在的 2.3 s 编译更慢。
- **拆分宿主二进制以复用链接**：Go 的构建模型不支持把已编译的 mygo/ant 当作"基础镜像"链接进新包，缓存命中后重链接 28 MB 仍要 ~1.3 s。

---

## 7. 下一步（按收益排序）

1. ~~单视图预览的插件接线~~ **已完成**：`-list` 输出全部可预览视图（name/pkg/file/kind/isMain，JSON），插件据此把"当前打开的文件"映射到"要预览的视图"，再用 `-pkg/-view` 启动。已在 Gallery 验证（359 个视图；`-list` 条目 → `-pkg/-view` 出画面 4.9 s）。
2. ~~重建后状态保持~~ **已做页面级还原**：宿主记录导航点击（`POST /api/click` JSON `{"text":…}` 通道，见 hostlib/session.go），重建前工具取走日志（`/api/navlog`），新宿主启动时按序重放——日志 `back on the view you were editing: replayed N click(s)`。应用实现 `SaveState/LoadState` 则做完整还原并跳过标签重放（避免真实点击被执行两次）；两者都保持"应用零改动"原则。
3. **把 A 的"同长文字"扩展到"同长度的任意字面量"之外的常见改动**：颜色枚举（`ant.Primary()`→`ant.Danger()`）、数值常量（`Space(2)`→`Space(3)`）。思路同补丁：在镜像里改写等长的立即数/引用，但需要先证明每种改法的机器码形状稳定。
4. **B 的条目族继续补**：Table 的列头与数据行（按结构体字段名渲染列头，数据行留样例）、Select 的选项列表、Tree 的节点。校验指标仍是 `-check` 的匹配数与 0 发明。
5. **IDE 插件 M1**（`ide-integration.md` §10）：起进程、读 `session.json`、iframe 嵌入，编译错误徽标。工具侧契约已稳定，插件只是一层壳；M2 依赖的 `-list` 已就绪。

---

## 8. 附：这轮的度量脚本

| 脚本 | 量什么 |
|---|---|
| `scripts/bench_reload.py` | 改动→重载完成的延迟（text / code 两档），以工具日志为准 |
| `scripts/verify-frame.mjs` | 线框页在真浏览器里是否按 Go 语义响应 |
| `scripts/verify-nav.py` | 导航记忆：重建后新宿主是否回到原视图 |
| `scripts/frame_fidelity.py` | 同一视图的线框截图与真实 UI 截图并排 |
| `mygo-frame -check` | 线框文本 vs 真实 UI 文本逐页比对 |
| `scripts/sh.py` | Windows 上用 Git 自带的 bash 代跑仓库里的 bash 验收脚本 |

---

## 9. VSCode 扩展（vscode-ext/，已实现）

发布形态的集成：`.vsix` 离线安装，**工具二进制随包分发**（`bin/mygo-preview-<GOOS>_<GOARCH>.exe`），激活时自动装到 `%LOCALAPPDATA%/mygo-preview/bin`（版本化文件名，旧预览不被文件锁卡住）——安装即用，无需 go build。

体验对标 Flutter Widget Previewer：

- **分栏常驻**：预览面板 dock 在编辑器旁边，不抢焦点，跨视图复用不重建
- **自动跟随**（默认开）：打开 view 文件 150 ms 内切预览；光标漂移 700 ms 防抖；保存后确认视图不丢——全程无按钮
- **CodeLens**：每个 view 函数上方 `👁 Preview` 按钮（自动跟随关闭时的手动路径）
- **聚焦卡片**：切到组件视图时宿主 fit-to-content（两轮包围盒收敛），页面渲染成居中白卡片；工具栏"整应用"一键回到完整程序
- **状态栏**：当前视图名、编译中转圈、编译错误红标（错误详情进输出面板，旧画面继续服务）

验收：`.vsix` 打包→`code --install-extension`→伪 VSCode stub + 伪宿主 HTTP 的全流程模拟（自动启动 + 4 事件防抖合并为 1 次 -at）+ 真实 Gallery 的 -at 切换截图对比。

## 10. 发布前清单（剩余）

- [ ] 跨平台二进制：CI 里构建 darwin/linux 的 `mygo-preview-<GOOS>_<GOARCH>` 进包
- [ ] 扩展图标（128×128 PNG，marketplace 要求）
- [ ] publisher 账号（marketplace / Open VSX）
- [ ] `vsce publish` 前跑一遍 `scripts/sh.py scripts/verify-compat.sh` 作为发布门禁
