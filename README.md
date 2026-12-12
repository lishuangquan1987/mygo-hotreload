# mygo-hotreload

给 [mygo](https://github.com/egoist/mygo)（Go 写原生 UI 的框架）做的一次性能体检，以及一个跑通的**半热重载**原型：按 `r` 重载界面，**状态不丢，不用重新编译**。

> 结论先说：慢的不是"刷新界面"，而是"重新链接一个 17 MB 的二进制，再冷启动一个进程"。而按 `r` 刷新这件事，在 Go 里可以做到 **4–5 ms**。

## 三组数字

| 场景 | 原始 | 优化后 | 手段 |
|---|---|---|---|
| 改应用代码 → 新窗口可交互 | **1.21 s** | **0.76 s** | `-s -w`、`-buildvcs=false`、轮询 250→100 ms |
| 改框架 `ui` 包任意一行 | **7.03 s** | 6.73 s | 无（`ui` 是 20 万行单包，编译主导） |
| 改 `theme.json` → 界面更新 | — | **4–5 ms** | 重读数据 + 重建视图，零编译 |

<p align="center">
  <img src="assets/reload-before-after.png" width="720" alt="按 r 前后：计数保持为 3，字号与间距改变">
</p>

左边点击三次后 `count 3`；把 `theme.json` 的 `scale` 改成 1.5、`gap` 改成 26，按 `r`。右边**计数还是 3**，样式已经变了。

## 快速开始

**环境要求**：[Go](https://go.dev/dl/) ≥ 1.27（`go.mod` 与 mygo 的要求一致）、任意现代浏览器。无需 CGO、无需 GPU、无需窗口系统——Windows / macOS / Linux 均可直接跑。

### 想要 gopls 那种感觉：golive

上面那个工具是「保存即重编译重启」，浏览器每次都要重连。如果你要的是编辑器里 gopls 的体感——**进程常驻、文件一变就知道、按 `r` 才换上新版本、页面不闪**——用 `cmd/live`：

```bash
go build -o golive.exe ./cmd/live
golive.exe E:\path\to\your-mygo-app      # http://127.0.0.1:5180
```

保存 `.go` 只做后台编译（旧画面不动，右上角变 `ready`），按 `r` 再原子切换（**25–48 ms**）；保存 `theme.json` 直接进程内重建（**8–9 ms**，状态不丢）；编译失败时错误推到页面顶部，旧版本继续服务。

一个包里有多少个界面都行：启动时把它们全扫出来，右上角下拉框直接切（**3–7 ms**，不编译不重启），按 `r` 换代码后还停在刚才那个界面上。

原理是把 gopls 的**结构**搬过来：常驻进程持有对外端口 → renderer 在随机端口 → 反向代理切换 → SSE 推送 → fsnotify 事件。详见 [`cmd/live/README.md`](cmd/live/README.md)。

### 用在真实项目中：mygo-preview 工具（推荐）

把这个仓库编译成一个 exe，指向**任何** mygo 原生 UI 项目，立刻获得浏览器实时预览：

```bash
# 一次性：编译工具
git clone https://github.com/lishuangquan1987/mygo-hotreload
cd mygo-hotreload
go build -o mygo-preview.exe ./cmd/mygo-preview

# 日常：在你的 mygo 项目根目录（或任意路径传入项目目录）
mygo-preview.exe E:\path\to\your-mygo-app
# 浏览器自动打开 http://127.0.0.1:5180
```

工具会自动完成：

1. **扫描视图函数**——在项目里找"无参数、构建 `ui.*` 元素"的导出函数（也可 `-view AppView` 指定）；
2. **生成 `mygopreview/main.go`**——约 20 行的桥接文件，import 你的视图包和预览宿主运行时（hostlib 会自动 vendor 到 `mygopreview/hostlib`，不污染你的源码）；
3. **编译并启动宿主**，浏览器实时预览；
4. **保存 `.go` 文件** → 自动重编译并重启（约 1–2s）；**编译失败** → 错误推送到浏览器顶部横幅，**上一个成功的界面继续显示**，不会白屏；
5. **保存 `theme.json`**（`-theme` 可指定）→ 宿主进程内热重建（约 4ms），**状态不丢、不重编译**。

你的项目只需要满足两个约定（都是 mygo 的最佳实践）：

- 视图函数放在**非 main 包**（如 `ui/app.go`），无参数；
- 持久状态（`ui.Signal` 等）用**包级变量**；`Textf` 直接传 Signal 本身而不是 `.Get()`；界面需要跟随信号变化的地方用绑定或 `ui.DynamicOn`。

完整交互（点击/拖动/滚轮/键盘/主题切换/窗口尺寸）见下文"预览器"一节。常用参数：

```bash
mygo-preview.exe -view AppView -addr :9000 -theme mytheme.json ./your-app
mygo-preview.exe -open=false ...   # 不自动开浏览器
```

### Demo 模式（体验机制）

仓库自带的两个演示程序，用于体验"半热重载"机制本身：

```bash
# 半热重载演示：浏览器打开 http://127.0.0.1:5190
go run ./cmd/hotreload

# 自检：验证"重载后状态还在"，无需浏览器
go run ./cmd/hotreload -selftest

# 预览器演示（内置示例设置页）：浏览器打开 http://127.0.0.1:5180
go run ./cmd/preview
```

**hotreload 演示玩法**：点画面里的 `+` 三次 → 计数变 3；编辑根目录 `theme.json` 的 `scale` / `gap` / `title` → **保存即自动重载**（或按 `r` 手动）；计数还是 3，样式已变。把 JSON 写坏试试：错误会显示在画面下方的红色框里，修正后自动恢复。

**preview 演示玩法**：页面中央是真实渲染的 mygo 原生 UI（设置页），点侧边栏切页、拖滑块、点色块、用键盘操作；顶部工具条切窗口尺寸（桌面/手机/平板）、明暗主题、1×/2× 渲染倍率。

### 把预览接进你自己的代码（手工方式）

不想用工具生成？把 `hostlib` 加进你的项目，一行代码启动预览：

```go
import host "github.com/lishuangquan1987/mygo-hotreload/hostlib"

func main() {
	// 正常的窗口应用入口保留不动；预览走单独的 wrapper
}
```

```go
// mygopreview/main.go —— 工具生成的就是这个
host.Serve(host.Options{
	View:      ui.AppView,      // 你的视图函数
	Width:     900, Height: 620,
	Addr:      "127.0.0.1:5180",
	ThemeFile: "theme.json",    // 热重载的样式文件
	OnReload:  ui.LoadTheme,    // 每次重载前重读外部数据
})
```

## 仓库里有什么

```
cmd/mygo-preview/  预览工具 exe：扫描视图 → 生成 wrapper → 编译运行 → 源码变更自动重编译
hostlib/           可嵌入的预览宿主运行时（ui.Tester 光栅 → PNG 流 → 浏览器交互）
cmd/hotreload/     半热重载演示：常驻 store + 可重建视图 + r 键 + theme 监听
cmd/preview/       预览器演示：内置设置页示例
docs/analysis.html 源码级性能分析报告（含全部实测方法）
docs/mygo-dev-fast.patch  3 处改动、15 行的加速补丁，已编译验证
theme.json         可热替换的样式数据
assets/            对比图与预览截图
```

## 为什么 `mygo dev` 慢

一次保存，`mygo dev` 依次做：轮询快照 → 全量 `go build` + 链接 → SHA-256 指纹 → 替换产物 → 停旧进程 → 冷启动新进程。

| 阶段 | 应用代码改动 | 框架 `ui` 改动 |
|---|---|---|
| 文件监听（250 ms 轮询 + 双 tick 确认） | 250–500 ms | 250–500 ms |
| `go build`（编译 + 链接） | ~800 ms | ~6.4 s |
| 指纹 / 落盘 / 停旧 / 启新到就绪 | ~100 ms | ~100 ms |
| **端到端** | **1.21 s** | **7.03 s** |

三个关键点：

1. **链接占大头。** 单次 1.72 s 的构建里，`go tool link` 占 1.23 s。Go 没有增量链接，每次都是整程序。
2. **轮询比看上去慢一倍。** `watch.go` 要"连续两个 tick 不变"才触发，250 ms 实际是 250–500 ms。
3. **框架开发慢一个数量级，是包边界问题。** `ui` 是 1013 个文件、20.2 万行的**单个 package**。改一个组件，整个包重编 5.8 s。这不是调编译参数能解决的。

## 半热重载怎么工作

Flutter 的 `r` 能改结构还保状态，是因为 Dart VM 支持运行时替换 class 的函数体。Go 编译成静态机器码，没有这个能力。所以这里换了个思路：**不替换代码，只替换数据和视图树**。

核心只有一句：**视图不是状态的持有者。**

```go
var st = &store{count: ui.NewSignal(0)}   // 宿主持有，进程活着就在
func build() {                            // 视图只是读它的纯函数
    ui.Textf("count %d", st.count)
}

func reload() {
    th = loadTheme("theme.json")    // 重读外部数据
    tt.Close()
    tt = ui.NewTester(build, w, h)  // 重建整棵树 + layout，约 4 ms
}
```

按 `r` 只丢掉 element 树，`store` 一动不动。对比 `mygo dev` 的默认写法——`n := ui.NewSignal(0)` 写在 view 里，进程一重启全没。

按改动类型分三档：

| 你改了什么 | 机制 | 延迟 |
|---|---|---|
| `theme.json`：颜色、字号、间距、文案 | 重读数据 → 重建视图 | **4–5 ms** |
| 结构：加控件、改嵌套 | IR 热替换（未实现） | 估 30–80 ms |
| 逻辑：新组件、事件 | 快速重编 → 换模块 | 0.6–0.8 s |

第二档需要视图先输出 IR 再由宿主建树，能改版式、改不了逻辑（闭包、条件分支、事件函数无法可靠回放）。所以不做主线。

## 预览器原型

`cmd/preview` 用 `ui.Tester` 把真实 native UI 光栅成 PNG，浏览器负责显示与输入映射。没有 GTK、没有 GPU、没有窗口。

| 指标 | 实测 |
|---|---|
| 视图构建 + 布局 + 绘制（首帧） | 20 ms |
| CPU 光栅 1×（900×620） | 0.3–1.1 ms |
| CPU 光栅 2×（1800×1240） | 8.7 ms |
| PNG 编码 2× | 32 ms（唯一瓶颈） |
| 输入事件 → scene 更新 | 0.12–0.23 ms |

输入映射覆盖：鼠标点击、**按下-拖动-抬起**（滑块可拖）、滚轮、hover（服务端把 `Tester.Cursor()` 映射成 CSS cursor，鼠标形状与真窗口一致）；键盘覆盖可打印字符、方向键、Enter/Esc/Tab、Home/End/PageUp/PageDown、F1–F12、以及 Ctrl/Shift/Alt 修饰组合。

两个 MyGo 的实战教训（预览器 demo 里踩过、已修复）：

1. **持久 Signal 不能在 view 里创建**——view 每次重建都会生成新信号，回调里 Set 到的是旧信号，状态永远不更新。状态必须像 `cmd/hotreload` 那样放在包级变量。
2. **视图体里的 `Get()` 读不会让界面跟随信号**——view 只在窗口打开时跑一次，之后只有"绑定"（`Textf`、`Style` 的函数形式）或 `ui.DynamicOn` 才会在信号变化时重建。侧边栏选中态用 `ui.DynamicOn(st.page.Get, ...)` 实现。

它和真机共用 `internal/scene` 与 `internal/text`，布局与字体度量同源；预览不了的是系统材质、原生菜单、对话框和 WebView。

## 限制

- 逻辑与结构改动仍需 `go build`，约 0.6–0.8 s。想做到 100 ms 只能上解释器或 wasm 组件化，代价是类型安全或运行时性能。
- 样式只能覆盖"从 `theme` 读"的值；硬编码在代码里的字号改不了。生产化需要编译期注入 `file:line` 稳定 key。
- 实测环境是 Linux 容器（3 vCPU、无 GPU、Xvfb 软件渲染）。macOS 的签名、Windows 的杀软扫描未实测，绝对值会更大，但结构比例一致。

## 复现

```bash
git clone --depth 50 https://github.com/egoist/mygo
cd mygo
go build -o /tmp/counter ./examples/counter-native

# 单次增量构建
touch examples/counter-native/main.go
time go build -o /tmp/counter ./examples/counter-native

# 应用补丁
git apply /path/to/docs/mygo-dev-fast.patch
go build -o /tmp/mygo ./cmd/mygo
```

## License

MIT
