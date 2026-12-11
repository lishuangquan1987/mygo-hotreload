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

### 1. 克隆并启动

```bash
git clone https://github.com/lishuangquan1987/mygo-hotreload
cd mygo-hotreload

# 方式 A：半热重载演示（端口 5190）
go run ./cmd/hotreload

# 方式 B：UI 预览器（端口 5180）
go run ./cmd/preview
```

两条命令各自独立，选一条跑即可；也可以同时开两个终端都跑。启动后按提示在浏览器打开对应地址（`http://127.0.0.1:5190` / `http://127.0.0.1:5180`）。

### 2. 玩转半热重载（cmd/hotreload）

打开 `http://127.0.0.1:5190` 后：

1. 点画面里的 `+` 三次，计数变成 3；
2. 用任意编辑器打开仓库根目录的 `theme.json`，改 `scale`（字号倍率）/ `gap`（间距）/ `title`（文案）；
3. **保存即可**——100ms 内界面自动刷新，什么键都不用按；
4. 也可以在页面上按 `r`（或点 Reload 按钮）手动重载；
5. 观察：**计数还是 3**（状态由宿主持有，重载不丢），样式已经变了。页面底部显示重载耗时与统计。

把 JSON 写坏试试（比如删个逗号）：错误会显示在画面下方的红色框里，修正保存后自动恢复——不会静默失败。

不想开浏览器？跑自检验证核心机制：

```bash
go run ./cmd/hotreload -selftest
# 输出 before/after 的界面文本与重载耗时，count 3 → 3 即状态保留
```

### 3. 玩转 UI 预览器（cmd/preview）

打开 `http://127.0.0.1:5180` 后，页面中央是一张真实渲染的 mygo 原生 UI（设置页样式），可以直接交互：

| 操作 | 效果 |
|---|---|
| 点击 / 拖动 / 滚轮 | 点侧边栏切页、拖 TEXT SIZE 滑块、点色块换主题色 |
| 键盘 | 输入字符、方向键、Enter/Esc/Tab、Home/End/PageUp/PageDown、F1–F12、Ctrl/Shift/Alt 组合 |
| 顶部工具条 | 切窗口尺寸（桌面/宽屏/手机/平板）、明暗主题、1×/2× 渲染倍率 |

顶部 `meta` 区域实时显示每帧耗时（frame / raster / png）。鼠标形状与真窗口一致（服务端把 `Tester.Cursor()` 映射成 CSS cursor）。

### 常用参数

```bash
go run ./cmd/hotreload -addr :8080          # 改监听地址
go run ./cmd/hotreload -no-watch            # 关闭 theme.json 自动监听，只按 r
go run ./cmd/hotreload -selftest            # 无浏览器自检后退出
go run ./cmd/preview -addr :9000            # 改监听地址
go run ./cmd/preview -w 1280 -h 800         # 初始窗口尺寸（DIP）
```

### 把它接到你自己的 mygo 项目

两个 `cmd` 都是模板：把 `cmd/hotreload/main.go` 里的 `build()` 函数换成你应用的视图，`store` 换成你的状态结构体，`theme` 换成你想热替换的字段——其余（HTTP 服务、文件监听、重载循环）原样复用。要点只有两条：

1. 状态（Signal、控件状态）放**包级变量**，不要在 view 里创建；
2. 想让界面跟随信号变化，用绑定（`Textf` / `Style` 函数形式）或 `ui.DynamicOn`，视图体里的普通 `Get()` 不会触发重建。

## 仓库里有什么

```
cmd/hotreload/     半热重载宿主：常驻 store + 可重建视图 + r 键
cmd/preview/       UI 预览器原型：ui.Tester 光栅 → PNG 流 → 浏览器交互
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
