# AGENTS.md

本仓库是 **mygo 原生 UI 的设计期预览器**：一个能指向任意 mygo 项目、在浏览器/编辑器里跑真实界面、改代码就重载的工具，外加一个静态线框生成器（mygo-frame）和一个 VSCode 扩展（vscode-ext/）。不是框架，不是 UI 库，不是截图工具。

参考实现与验收对象是 [`mygo-antdesign`](https://github.com/lishuangquan1987/mygo-antdesign) 的 Gallery（100 个控件页 / 353 个示例），以及仓库内 `testdata/v0app`（v0.x）、`testdata/v1app`、`testdata/v1func`（v1.x）。任何改动都应该先能答两句：**Gallery 还能逐页点开吗？两代 mygo 的样例还能点吗？**

## 心智模型

```
cmd/mygo-preview   把项目"折"进一个预览入口：找包 → 找 View → 生成入口 → 构建 → 托管 → 监听
hostlib            预览宿主：ui.Tester 在内存里渲染 → RGBA → 浏览器/编辑器；输入事件 → Tester 事件
cmd/mygo-frame     不编译项目：go/types 走 view 调用树 → 线框 HTML（带可交互的状态运行时）
vscode-ext         VSCode 扩展壳：启动工具、webview 内嵌预览、光标→视图切换、状态栏
```

两条互不干扰的事实：

1. **宿主是版本无关的**。`hostlib/host.go` 只依赖 tester 接口；`driver.go`（mygo v1.x）和 `driver_v0.go`（mygo v0.x）各实现一份。选哪个由 `cmd/mygo-preview/vendor.go` 在 vendor 时决定，判据是 `ui.NewTester` 的签名，不是 go.mod 里的版本号（项目可能 `replace` 到本地 mygo）。
2. **目标项目零改动**。所有生成物在 `<项目>/.mygopreview/`（点开头，go 工具忽略），通过 `-overlay` 和 `-modfile` 生效。

## 不可破坏的约束

- **不许写目标项目的磁盘文件**。生成入口/改写 main.go 一律走 overlay 指向 `.mygopreview/`；依赖接线走 `-modfile`。
- **overlay 只能改文件内容，不能造目录**。新增入口必须落在已存在的包目录里（`<pkg>/zz_preview_entry.go`）。
- **改写 main.go 时保留 package 级声明**。只把 `func main` 换成 `previewMain`，被其他文件引用的声明必须留下。
- **不要 import 目标包**。`package main` 不可被 import；走 overlay 才是正路。
- **hostlib 不新增第三方依赖**。它要被 vendor 进别人的 module，依赖越少越好（现在只有 mygo 本身）。fsnotify 只在工具侧（cmd/mygo-preview/watch.go）。
- **宿主不得依赖目标项目的 mygo 版本**。需要版本差异就进 driver，不要 if 散落在 host.go。
- **两代 mygo 必须同时可用**。改动 Tester 调用、键名映射、视图签名处理时，跑 `python scripts/sh.py scripts/verify-compat.sh`。
- **扩展必须安装即用**。工具二进制随 vsix 分发（`vscode-ext/bin/`，命名 `mygo-preview-<GOOS>_<GOARCH>.exe`），激活时自动装到 `%LOCALAPPDATA%/mygo-preview/bin`——不许让用户 go build。

## 构建与验收

```bash
go build ./... && go vet ./... && go test ./...

# 两代 mygo 的端到端验收（bash 脚本；Windows 用 sh.py 代跑）
python scripts/sh.py scripts/verify-compat.sh
# 期望：三套样例 frame ok / navigate ok / state ok / buildErr empty

python scripts/sh.py scripts/verify-interact.sh   # 交互：一次点击一次、hover 重绘、滚轮
node scripts/verify-frame.mjs                     # 线框页在真浏览器里响应点击/输入
node scripts/verify-browser.mjs --fresh           # 预览页真浏览器（无头 Edge + CDP）
python scripts/verify-nav.py                      # 导航记忆：重建后回到原视图
python scripts/verify-hotvalues-gallery.py        # Gallery 重建后的字面量热更新（缓存包 / 重新检查的包）
python scripts/bench_reload.py ../mygo-antdesign both   # 改动→可见延迟基准

# 真实项目验收
./mygo-preview.exe -open=false ../mygo-antdesign
# 浏览器打开 / 编辑器里 alt+shift-p
```

## 踩过的坑（改代码前先读）

**Tester 相关**

- `Find(text)` 返回第一个同名标签，可能是 0×0 的裁剪副本；用 `ClickLabel`。
- 长列表只渲染视口内的行：按标签点击必须"回顶部+逐行下扫"。
- v0.x 滚轮 dy 是像素不是行数。
- 一次物理点击只上报 `pressedown`+`pressup`；补 `click` 就是双激活。
- 页面不许假设窗口尺寸，从 `/api/stats` 的 `w/h/scale/appW/appH` 取。

**文件监听（重要教训）**

- **NTFS 上同长度覆写不更新 LastWriteTime**（元数据延迟）。`{gap:12}→{gap:16}` 就是这种编辑。文件监听必须用 fsnotify（内核事件），mtime 只能当"值得读一次"的提示；变更判定必须**比对内容**。源码监听（cmd/mygo-preview/watch.go）与主题监听（hostlib watchTheme）都因此改过。
- mtime 轮询只做兜底（网络文件系统可能无事件）。

**文字就地替换（Windows）**

- 判定用**位置对齐**的字面量序列 diff，不是多重集——多重集认不出"重复词改一处"。
- 出现次数上限是防失控的保险（4096），不是语义限制：改字面量就该改掉它所有出现（Gallery 里 `保存` 出现 51 次）。
- 任何失败必须静默退回重编译；`MYGO_PREVIEW_VERBOSE=1` 看退回原因。

**视图探测**

- 有返回值的函数不是视图（`Run() error` 是启动函数）——探测必须过滤，否则把启动函数当视图调用会静默失败。
- "app 实例在 Run() 里组装"的项目（如 mygo-music）预览不了：需要 `NewApp()` 式构造器 + `(*T).View`。诊断信息要直说。

**扩展（vscode-ext）**

- 工具二进制命名 `mygo-preview-<GOOS>_<GOARCH>.exe`（GOOS_GOARCH 规范名，不是 windows-amd64）。
- 全局安装目录用**版本化文件名**：旧版本预览还在跑时文件锁会让覆盖失败，版本名并存。
- package.json 别用 PowerShell 的 Set-Content -Encoding UTF8 写（BOM 会让 vsce 拒绝）；用 `python .tmp/fix_pkg.py` 改版本。
- Zed 没有 VSCode 的 webview 能力（扩展 API 无自定义面板）——Zed 侧用 tasks + 全局 keymap（`.zed/tasks.json` + `%APPDATA%/Zed/keymap.json`），命令行 `-at` 共享。

**一轮的时间都在哪（别再每轮跑 `go list`）**

`重建完成` 这一行按阶段报时间（等待/快照/热值判定/准备/插桩/编译/换进程/宿主启动；`MYGO_PREVIEW_VERBOSE=1` 带子项）。Gallery 上 `go build` 之外的 6.5 s 压到约 1.7 s，靠的是缓存而不是更快的编译：`go list -deps -export`、`go list -m`、类型检查、站点收集、视图发现的解析树全部按内容缓存（`listing.go`、`checkcache.go`、`project.go` 的 `fileFacts`）；每轮只读一次源码树。加新的每轮工作前先看这行日志。

缓存的类型检查必须和这一轮共享同一批 `*types.Package`：go/types 比较的是类型**身份**不是名字，两轮各自导入同一个外部包会让同一个类型被判为"不兼容"，整个包被静默跳过插桩。

**构建偶发失败（exit status 5）**

沙箱/CI 里工具活不过启动它的命令时，派生的子进程会被作业对象拒绝：把"启动+改文件+断言"放进同一条命令。杀毒扫描新 exe 的应对：构建到 TEMP、退避重试、无诊断才重试。

## 重载语义（别改回去）

- `r` / 「重建」= 把代码改动拿进来：sourcesChanged 为真重编译换进程，为假原地重建。
- 编译中要把 `building=true` 推给宿主。
- 重编译前先 POST /api/dump（应用实现 SaveState 时）+ fetchNavLog（导航记忆）；新宿主启动时恢复。
- 准备阶段必须便宜：vendorHostlib 用 stamp 跳过重复 vendor。

## 目录约定

| 路径 | 说明 |
|---|---|
| `cmd/mygo-preview/` | 工具主链路（project/transform/app/vendor/walk/at） |
| `hostlib/` | 预览宿主 + 两个 driver + session.go（导航记忆）+ source.go（go:embed） |
| `cmd/mygo-frame/` + `internal/frame/` | 静态线框（live.go 把状态编译成 JS） |
| `vscode-ext/` | VSCode 扩展（bin/ 是随包分发的工具二进制） |
| `.zed/` | Zed 的任务模板（键位在用户全局 keymap） |
| `testdata/` | 三套验收样例（v0app / v1app / v1func） |
| `scripts/` | 验收脚本（bash + sh.py 代跑；verify-nav/bench_reload/verify-frame 用 python/node） |
| `docs/design-preview.md` | 两条方案的设计、实测数据与取舍（含与 mygo dev 的对比） |
| `docs/ide-integration.md` | IDE 集成契约（session.json 字段、HTTP 接口）——破坏性变更视为破坏发布 |
