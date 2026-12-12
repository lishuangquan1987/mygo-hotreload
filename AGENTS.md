# AGENTS.md

本仓库是 **mygo 原生 UI 的设计期预览器**：一个能指向任意 mygo 项目、在浏览器里跑真实界面、改代码就重载的工具。不是框架，不是 UI 库，不是截图工具。

参考实现与验收对象是 [`mygo-antdesign`](https://github.com/lishuangquan1987/mygo-antdesign) 的 Gallery（100 个控件页 / 353 个示例，mygo v0.11.1），以及仓库内 `testdata/v0app`（v0.x）、`testdata/v1app`、`testdata/v1func`（v1.x）。任何改动都应该先能答两句：**Gallery 还能逐页点开吗？两代 mygo 的样例还能点吗？**

## 心智模型

```
cmd/mygo-preview   把项目"折"进一个预览入口：找包 → 找 View → 生成入口 → 构建 → 托管 → 监听
hostlib            预览宿主：ui.Tester 在内存里渲染 → PNG → 浏览器；浏览器事件 → Tester 事件
```

两条互不干扰的事实：

1. **宿主是版本无关的**。`hostlib/host.go` 只依赖 `tester` 接口；`driver.go`（mygo v1.x）和 `driver_v0.go`（mygo v0.x）各实现一份。选哪个由 `cmd/mygo-preview/vendor.go` 在 vendor 时决定，判据是 `ui.NewTester` 的签名，不是 go.mod 里的版本号（项目可能 `replace` 到本地 mygo）。
2. **目标项目零改动**。所有生成物在 `<项目>/.mygopreview/`（点开头，go 工具忽略），通过 `-overlay` 和 `-modfile` 生效。

## 不可破坏的约束

- **不许写目标项目的磁盘文件**。生成入口/改写 main.go 一律走 overlay 指向 `.mygopreview/`；依赖接线走 `-modfile`。现存代码如果出现"往项目里写 main.go / 改 go.mod"，那是 bug。
- **overlay 只能改文件内容，不能造目录**。新增入口必须落在**已存在的包目录**里（`<pkg>/zz_preview_entry.go`），实体文件可放任意位置。
- **改写 main.go 时保留 package 级声明**。只把 `func main` 换成 `previewMain`，`var version = "dev"` 这类被其他文件引用的声明必须留下（Gallery 的 `sidebar.go` 就用了 `version`）。
- **不要 import 目标包**。`package main` 不可被 import；走 overlay 才是正路。也正因为如此，目标里的 `internal/` 导入天然可用。
- **hostlib 不新增第三方依赖**。它要被 vendor 进别人的 module，依赖越少越好（现在只有 mygo 本身）。
- **宿主不得依赖目标项目的 mygo 版本**。需要版本差异就进 driver，不要 if 散落在 host.go。
- **两代 mygo 必须同时可用**。改动 Tester 调用、键名映射、光标类型、视图签名处理时，两代都要过一遍 `scripts/verify-compat.sh`；只验一代等于没验。

## 构建与验证

```bash
go build ./... && go vet ./... && go test ./...

# 两代 mygo 的端到端验收（自足，不需要别的仓库）
bash scripts/verify-compat.sh
# 期望：三套样例各自 frame ok / navigate ok / state ok / buildErr empty

# 真实项目验收（需要 mygo-antdesign 在旁边）
go build -o mygo-preview.exe ./cmd/mygo-preview
./mygo-preview.exe -open=false ../mygo-antdesign
curl -s -o frame.png http://127.0.0.1:5180/frame.png        # 200 + ~70 KB
curl -s "http://127.0.0.1:5180/api/click?text=Table"        # {"ok":true}
curl -s http://127.0.0.1:5180/api/stats                     # buildErr 必须为空

# 逐页巡检（页面名可从 samples.Pages() 打出，逗号分隔）
./mygo-preview.exe -open=false -shots ./shots/gallery -pages "Button,Theme,...,DiffView" ../mygo-antdesign
# 期望：walked 100 pages，无 label not found
```

`-mode lib`（非 main 包）与 `-mode design`（解释源码）是旁路，改动主链路时顺手各跑一次。

改到 `hostlib/page.go`、输入映射、帧投递时，**必须**跑 `scripts/verify-interact.sh` 与 `scripts/verify-browser.mjs`：前者用 HTTP 量后端行为，后者证明"页面自己的 JS 在真浏览器里"也能把 hover/点击/滚轮/键盘送进去（坐标错位、双激活、吞输入这三个 bug 只有在真浏览器里才暴露）。

改到 driver、vendor 选择、或 Tester 调用时，**必须**跑 `scripts/verify-compat.sh`：它是唯一能同时覆盖两代 API 的检查，`go build` 只能证明其中一代能编译（`driver_v0.go` 带 `//go:build mygo_v0`，本仓库不编译它）。

## 踩过的坑（改代码前先读）

**Tester 相关**

- `Find(text)` 返回**第一个**同名标签，可能是被裁剪成 `0×0` 的副本；用它算坐标会点到空处。要点元素请用 `Tester.Click(label)`，它会挑可达实例。
- 标签矩形只反映**最近一次绘制**的帧。滚动后立刻 `Find` 拿到的是旧值；`Tester.Scroll` 内部会 settle，但"滚动 → 判断"之间不要假设还有别的时机。
- 长列表/侧栏**只渲染视口内的行**，视口外的行要么没有，要么是空矩形。所以"按标签点击"必须"回顶部 → 逐行下扫"，不能一步跳到底（跳过头就永远找不到）。
- mygo v0.x 的滚轮 `dy` 是**像素**（`Precise: true`），不是行数；实测 1 单位 ≈ 1 px。跨版本用 `scrollStep` 现场标定，别硬编码。
- `Tester.Close()` 在 v0.x 不存在，driver 里退化成 `SetWindowHidden(true)`；v1.x 才有真 `Close`。

**构建相关**

- Windows 上正在运行的 exe 不能被覆盖：换 exe 前必须先 kill 宿主，并且 `rename` 要有重试（残留进程会占住 1–2 秒）。
- `-modfile` 里的相对 `replace` 是按 module root 解析的，用相对路径传 `-modfile` 会解析错位；工具内部一律传**绝对路径**。
- `runtime.LockOSThread()` 放在生成入口的 `main` 首行；Tester 在部分平台依赖主线程。
- 生成入口要先调 `previewMain()`（跑项目 main 里的注册/语言设置），**再**构造 app 对象——顺序错了会拿到空注册表（Gallery 的 `samples.Pages()` 就是空的）。
- 一次物理点击只能上报 **`pressedown` + `pressup`**。再补一个 `click` 就是两次激活：开关类控件切两次等于没切，看起来"点了没反应"（Gallery 的 demo 按钮会 +2）。
- 页面**不许假设窗口尺寸**，必须从 `/api/stats` 的 `w/h/scale` 取。历史 bug：页面把 1280×800 硬套成 900×620 显示，坐标换算整体错位，点到的地方和看到的地方不是同一个控件。
- 脏帧判定不能只看"是否有待处理帧"（`Tester.FramePending`）：hover 这类重绘发生在**事件处理内部**，等你去问的时候帧早就画完了、pending 已经清空。宿主的做法是：任何输入都把帧标脏，栅格化后再用像素 memcmp 决定要不要真的发出去。
- `/frame.raw?since=N` 的语义是"客户端手里是第 N 帧"：`N==0`、`N` 落后、或 `N` 超前（宿主重启把计数归零）都必须补发整帧，否则页面会永久停在旧画面。
- 启动宿主**必须**带 `MYGO_PREVIEW_PARENT=1` + 一个 pipe 当 stdin（`hostlib/parent.go` 的看门狗靠它）。少了它，工具被强杀/崩溃后宿主会活着占住端口、并在 Windows 上锁住 exe，下一次构建直接失败；这也是本地调试时反复出现的"port already in use"。

**改写相关**

- 摘语句要按"任意位置的调用"判断，不只是语句开头：`if err := mygo.App.Run(); err != nil {…}` 是最常见形状。
- 含阻塞调用的 `WhenReady(func(){…})` 整块丢掉：headless 重放它会真的开窗口。
- 丢语句后局部变量会变成未使用（编译错误），改写成 `_ = expr`，同时把 `:=` 换成 `=`。
- 剪 import 要按"标识符是否还被引用"判断，`_`/`.` 别名永远保留。改完必须能 `parser.ParseFile` 通过——测试里有断言。

## 代码风格

- 注释解释**为什么**（平台差异、踩坑原因、取舍），不复述代码。这个仓库的注释是文档的一部分。
- 错误信息面向使用者："视图是 (*T).View 但找不到 NewT() 构造函数"，而不是 `nil pointer`。
- 日志只在状态变化时打（构建耗时、失败、换页巡检），不要每帧刷屏。
- 新增导出 API 要能只说一句话；说不清就说明设计没收敛。

## mygo-frame（静态线框模式）

- 代码：`internal/frame`（分析+走树+渲染）与 `cmd/mygo-frame`（CLI）。跑法：`go run ./cmd/mygo-frame -project ../mygo-antdesign`。
- 架构：go/types 载入 app 包（依赖保持编译态）→ 找 `func(*ui.Context)` → 调用树 → Node → HTML。**翻译对象是 mygo 原生 ui**（Element 356 方法 ≈ CSS），ant 是扩展包（`applyAnt`）。
- 走树规矩：builder 变量立即输出、`Children(func)` 后挂子树（渲染在整棵走完之后）、同包函数递归（`visiting` 防环）、if/for/switch 变成带标签的块、`ui.Local` 等状态工厂跳过（`uiSkip`）。
- 诚实规则：动态文本 `«表达式»`、未知组件虚线占位、页脚统计覆盖率。**不要发明运行时值。**
- 已知边界：字体度量差一点；复杂逻辑不执行；未映射的方法/组件在 `st.Unknown` 里列出——补映射表是持续工作（ant 还剩 ~100 个组件未映射）。

## 解释器引擎（ixgo）：结论已固化，别再重跑

- 实验装置在 `scripts/ixgo-spike/`，结论在 `docs/ixgo-engine.md`。**不要重新调研 yaegi / wasm / ixgo 的可行性**——都已实测并记录。
- 一句话结论：只解释 view + 原生绑定 ui/ant 时，5 行 view 是 **86–157 ms 且像素逐字节相同**；但真实 view 卡在**泛型**（`ui.Local(` 296 处，`qexp` 无法导出泛型符号）。
- 要走这条路，第一步是**单态化 shim 生成器**（`go/types` 推 T → 生成包装函数 → overlay 改写被解释的包），不是接引擎。判据：真实 `gallery` 装载 <2 s。
- 关键配方（少一个就跑不起来）：`_ "github.com/goplus/ixgo/pkg"`（标准库绑定）、`_ ".../icall2048"`（方法桩 512 不够）、`qexp` 生成绑定、`ixgo.RunFile` 每轮新 Context。

## 多项目模式

- 一个工具进程可以带多个项目（位置参数 >1）：每个项目一份 `cfg` + 一个 `gen`，各自 `supervise` 在独立 goroutine 里。**不要再用包级全局保存"当前项目"**（曾经的 `currentProject` 就是这么坏的），一律走 `gen.proj`。
- 端口：`-addr host:PORT` 时按索引递增，`:0` 时保持 `:0` 让系统分配。
- 日志用 `cfg.tag`（`[项目名] `）前缀，否则多项目输出无法分辨。
- 项目之间只通过**登记表**（`os.UserCacheDir()/mygo-preview/previews/*.json`）互相发现；宿主写自己的条目、退出时删，`/api/workspace` 列表会对每条 `/api/ping` 探活。这个目录是机器级共享的，`MYGO_PREVIEW_REGISTRY` 可覆盖。
- 页面顶部的项目切换器就是"跳转到另一个宿主的 URL"，不做反向代理、不改子路径：每个项目的页面与状态各归各的。

## 重载语义（别改回去）

- `r` / 「重建」= **把代码改动拿进来**：`sourcesChanged()` 为真就重编译换进程；为假就 `/api/reload` 原地重建（56 ms，保状态）。页面按钮走 `/api/rebuild` → 工具的 control server → `gen.wake`，**不要再让页面直接调 `/api/reload`**（那正是"改了文字按 r 没反应"的原因）。
- 编译中要把 `building=true` 推给宿主（`/api/building`），否则 5 s 的空窗看起来就是按钮坏了。
- 重编译前先 `POST /api/dump` 取状态快照（仅当 App 实现 `SaveState`/`LoadState`），新宿主启动时 `restoreState` 交还并删除快照。两个方法都可选，没有就是冷启动。
- 准备阶段必须便宜：`vendorHostlib` 用 `hostlib.stamp` 跳过重复 vendor，否则每次重建多花 300 ms。

## 文字就地替换（Windows）

`cmd/mygo-preview/patches.go` 判断"唯一变化是一个同长度字符串字面量"，`hostlib/patch_windows.go` 在**自己的进程镜像**里改写它，然后重建视图树（状态不丢）。

实现约束，改之前先读：

- 只碰 `MEM_IMAGE` 且 `AllocationBase == GetModuleHandle(nil)` 的区间；读写走 `ReadProcessMemory`/`WriteProcessMemory`，`VirtualProtect` 写前后还原；不把 Go 指针指向镜像（vet 会抓 uintptr→Pointer）。
- 长度必须相等：长度被编进机器码（`LEAQ ptr; MOVL len`），改长度必然错。
- 命中几处就改几处（gallery 用 `go:embed` 把示例源码编进镜像，代码块里也有同一段字面量），上限 `maxPatchOccurrences=32`，超过就退回重编译。
- 补丁后必须 `hp.reload()` 重建视图树，否则画面不变；工具侧成功后要 `rememberSources()`，否则下一轮会误判"源码又变了"而重编译。
- 任何失败都必须**静默退回重编译**——这是安全网，不能变成"补丁失败就没有更新"。`MYGO_PREVIEW_VERBOSE=1` 会打出退回原因。

## 构建偶发失败（exit status 5）：先看是不是作业对象

现象：`go build` 偶发返回 `exit status 5`，两个流都没有任何输出，而同样的命令从 shell 手跑必定成功。

已确认的一种成因：**工具活过了"启动它的那条命令"之后，它再派生的子进程会被外层作业对象拒绝**（本会话的沙箱就是这样；同一条命令内连续 8 次重建 0 失败，跨命令就成片失败）。真实用户在终端里跑不会遇到，因为终端进程一直活着。**在沙箱/CI 里验证重载时，把"启动工具 + 改文件 + 断言"放进同一条命令**，否则会误判成产品 bug。

另一种成因是杀毒实时扫描刚写出的 20+ MB exe（Defender 默认开启），表现为连续编辑时更容易失败。应对（已实现，别删）：

1. 构建输出写到 `%TEMP%/mygo-preview-build/build-<纳秒>.exe`，不复用固定文件名；再自己 `copyFile`（重试 40×100 ms）到 `.mygopreview/preview.exe.new` 后 rename 就位。
2. 输出里没有 `.go:`（即没有编译器诊断）就重试，退避 0.3/1/2/3/4 s，总计不超过 25 s；真实编译错误立刻返回，不重试。
3. 仍失败则用 shell 兜底（`cmd` / `bash`）各试一次。

## 对外契约（IDE 插件会依赖，别乱改）

预览器是"常驻服务 + JSON 接口"，`docs/ide-integration.md` 里有一套 VSCode 扩展骨架。以下约定被插件/脚本依赖，改动视为破坏性：

- `.mygopreview/session.json` 字段只增不减，`url` 永远可用（`-addr 127.0.0.1:0` 时靠它拿真实端口）。
- 启动日志行 `mygo preview on http://HOST:PORT/ (view WxH DIP)` 形状稳定。
- `/api/stats` 的 `w/h/scale/frame/buildErr`、`/api/input` 的 `kind` 只增不改。
- `-open=false`、`-addr :0`、`-pkg`、`-view`、`-shots/-pages` 不做破坏性变更。
- 服务**无鉴权**，只监听回环。任何"监听 0.0.0.0"的改动必须同时加 token 校验。
- `/api/workspace` 的条目字段（`id/project/url/pid/current`）只增不改；`/api/ping` 必须保持极轻量（切换器会并发探活）。
- `session.json` 的 `manager`（拉起宿主的 `mygo-preview` pid）必须一直写：脚本和插件靠它停进程。**只杀宿主会让监督循环立刻重建**，看起来像"停不掉"。
- 验收脚本默认**复用**已在运行的实例（别打断正在看预览的人）；要干净状态用 `--fresh` 或先 `stop_session`。

## 目录约定

| 路径 | 说明 |
|---|---|
| `cmd/mygo-preview/` | 工具主链路（project/transform/app/vendor/walk/design） |
| `hostlib/` | 预览宿主 + 两个 driver + `source.go`（go:embed） |
| `design/` | 源码解释器，仅 `-mode design` 使用，实验性 |
| `cmd/hotreload/`、`cmd/preview/` | 早期演示，保留可跑即可 |
| `testdata/v0app/`、`testdata/v1app/`、`testdata/v1func/` | 三个独立 module 的验收样例，覆盖两代 API 与两种视图形状 |
| `scripts/verify-compat.sh` | 两代 mygo 世代的端到端验收：起服务 → 取帧 → 点侧栏 → 点按钮 → 查编译错误 |
| `scripts/verify-interact.sh` | 交互验收：一次点击只加一次、hover 必须重绘、空闲不刷帧、滚轮真的滚 |
| `scripts/verify-browser.mjs` | 真浏览器验收（无头 Edge + CDP）：鼠标/滚轮/键盘打进页面并断言画面变化 |
| `scripts/lib.sh` | 三个验收脚本共用的库：构建、`session.json` 找端点、复用/停止实例 |
| `scripts/pixdiff/` | 两帧像素差异小工具（hover/点击到底改了什么） |
| `docs/ide-integration.md` | IDE 集成设计：进程/端口契约、VSCode 扩展骨架、里程碑 |
| `cmd/live/` | gopls 式常驻重建实验，与主线无关 |
| `assets/gallery/` | README 用的预览截图 |
| `.mygopreview/`（目标项目内） | 生成物，已在 `.gitignore` |

改动涉及生成物结构时，同步更新 README 的"它到底动了什么"一节；改动涉及 driver 选择时，同步更新上面的"心智模型"。
