# golive — 一个 gopls 形状的预览器

`golive` 把 mygo 项目的预览器做成 gopls 的样子：**一个常驻进程，文件一变它就知道，按 `r` 立刻换上新版本，浏览器不重连、不白屏。**

```bash
# 一次性：编译工具（在 mygo-hotreload 仓库根目录）
go build -o golive.exe ./cmd/live

# 日常：在你的 mygo 项目根目录（或把路径传进去）
golive.exe E:\path\to\your-mygo-app
# 浏览器自动打开 http://127.0.0.1:5180
```

```
  views: AppView, SettingsView, Toolbar     ← 启动时把你包里的界面都列出来
  ready · press r        ← 文件已保存、编译已完成，等你按 r
  compiling…             ← 正在编译，旧画面继续服务
  build failed           ← 编译失败，错误在横幅里，旧画面继续服务
  in sync · 34ms         ← 已切换，这次切换花了 34ms
```

## 三条命令

| 输入 | 做什么 | 实测 |
|---|---|---|
| 保存 `.go` | 后台编译，**不动**当前画面，编译完变 `ready` | 75–700 ms |
| 按 `r` | 把 `ready` 的构建换上去（新进程起好再切代理） | **25–48 ms** |
| 保存 `theme.json` | 进程内重建视图树，状态不丢 | **8–9 ms** |
| 右上角切界面 | 换一个 view 函数，重建视图树 | **3–7 ms** |

自动模式：`-auto`，或者点页面上的 **Auto** 按钮（保存即切换）。

## 一个项目不止一个界面

`golive` 启动时扫整个模块，把**同一个包里**所有「无参、构建 `ui.*`」的导出函数都注册进 wrapper：

```
  package ui (./ui)
  views   AppView, SettingsView, Toolbar
```

右上角下拉框就是这些函数，选一个就换，**不编译、不重启、不丢状态**（同一个进程里重建视图树，3–7ms）。

选择结果写在 `.mygopreview/.live/view` 里，renderer 每次 `OnReload` 时读它——这也是为什么按 `r` 换上新代码后，你还停在刚才那个界面上。

扫描规则和排序（分数高的在前）：

| 加分 | 条件 |
|---|---|
| +100 | 名字以 `View` / `Screen` 结尾，或就叫 `App` |
| +40 | 文件在 `ui/` 目录下 |
| +12 / 个 | 用到 `ui.Column`、`ui.Row`、`ui.Text`、`ui.Stack` |
| +0–40 | 函数体长度（一个真实的屏幕比一个 fragment 长） |

想要哪个排在前面、或者只想预览某一个，用 `-view SettingsView`。跨包的情况（`ui/` 和 `pages/` 各有一个 View）只取最高分那个包，其余用 `-view` 指过去。

只声明了一部分界面的 fragment（比如 `Toolbar`）也会出现在列表里——单独预览一个组件正好用得上。

## 为什么要这么设计

gopls 快，不是因为它有个更快的编译器，而是因为它的**结构**：

| gopls | golive |
|---|---|
| 常驻进程，编辑器连一次 | 常驻进程持有 5180，浏览器连一次 |
| 文件变化由客户端/fsnotify 通知 | fsnotify，事件到即知，不轮询 |
| 每次改动生成新 snapshot，旧 snapshot 继续服务未完成的请求 | 后台编译到 `.next`，旧 renderer 继续服务当前画面 |
| `publishDiagnostics` 主动推 | SSE 一条长连接推状态、错误、切换耗时 |
| 替换的是内存里的语法树，不是机器码 | 替换的是一个进程（这是 Go 的物理下限） |

四条对应四个文件：

- `watch.go` — fsnotify 递归监听 + 180ms 防抖 + 编辑器临时文件过滤（一次保存只触发一次编译）。
- `server.go` — 端口所有权。这个进程从头到尾占着 5180，renderer 跑在随机端口上，通过反向代理接进来。切换时**先起新的、等它 `/api/stats` 通、再改指向、最后杀旧的**，所以任何时刻都有 renderer 在服务。
- `sse.go` — 状态机（`boot → building → ready → applying → idle/failed`）推给所有打开的标签页。
- `page.go` — 页面由 supervisor 提供，不随 renderer 重启，所以 EventSource 和滚动位置、输入焦点都不会断。

旧的 `cmd/mygo-preview` 是「保存 → 编译 → 杀掉 → 重启 → 浏览器整页重连」，编一次切一次；现在是「保存只编译，按 `r` 才切」，而且编译失败时旧画面不动，错误直接出现在顶上。

## 它做不到什么

- **改逻辑必须重新编译。** gopls 从不运行你的程序，只做类型检查，所以它能靠换数据来"热更新"；Go 编译成机器码，函数体没法在运行时换掉。这里能做的是把编译藏到后台、把切换压到 30ms 左右。
- **改逻辑后包级状态会归零。** 新进程从零开始，`ui.NewSignal(0)` 就是 0。`theme.json` 这一档不丢状态（同一个进程里重建视图树），代码这一档会丢。要跨进程保状态，状态就不能住在 view 包里，得落到外部（文件、SQLite、或者 supervisor 转发的一份快照）。这和 Flutter 的 `r` 能保状态是同一件事的两面：Dart 换的是函数体，Go 换的是进程。
- **`r` 和输入框里的字母 r 有冲突。** 页面默认把 `r` 当快捷键；先按 `Esc` 会设一个闩，下一个 `r` 就打字进预览（而不是重建），再往后 `r` 又恢复成快捷键（底栏有提示）。真机上也一样：快捷键和文本输入本来就要抢键。

## 参数

```
golive [flags] [project-dir]

  -view SettingsView         默认显示哪个界面（也决定扫描哪个包）；不填按分数取
  -addr 127.0.0.1:5180       对外端口（整个会话都是这个）
  -theme theme.json          要热重建的样式/数据文件
  -auto                      保存即切换，不等 r
  -w 900 -h 620              初始窗口尺寸
  -open                      启动时打开浏览器（默认 true）
  -hostlib <import path>     hostlib 的 import 路径
```

`hostlib` 在第一次运行时会被 vendor 到项目的 `.mygopreview/hostlib`，wrapper 用私有的 `.mygopreview/live.mod`（项目 go.mod 的副本 + require/replace）编译——**项目自己的 go.mod / go.sum 不会被改写**，也不跑 `go mod tidy`。之后项目自带预览运行时，源码目录可以拿走。若 exe 不在仓库里，用 `MYGO_PREVIEW_HOME` 指向 `mygo-hotreload` 的 checkout。

## 项目需要满足的约定

和 `mygo-preview` 一样：

- 视图函数在**非 main 包**里，无参数，构建 `ui.*` 元素；
- 持久状态用**包级变量**；`Textf` 直接传 Signal 本身而不是 `.Get()`，需要跟随信号的地方用绑定或 `ui.DynamicOn`；
- 可选：定义 `func LoadTheme()`，每次重建前宿主会调用它重读外部数据。
