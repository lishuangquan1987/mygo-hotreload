# mygo 设计期预览

对任意 mygo 项目**改完代码立刻看到界面**，不用等每次 build 的长耗时。两个工具：

| 工具 | 是什么 | 什么时候用 |
|---|---|---|
| **mygo-preview** | 把项目折进预览入口，用 `ui.Tester` 渲染**真实控件**，像素流到浏览器，鼠标/键盘/滚轮全部可用 | 日常设计。像素级、完整交互 |
| **mygo-frame** | 不编译项目，静态分析 View 调用树，生成**带状态的线框站** | 没编译环境、想一次看完全部页面、发给没装 Go 的人看 |

设计、实测数据与取舍见 [docs/design-preview.md](docs/design-preview.md)；IDE 集成契约见 [docs/ide-integration.md](docs/ide-integration.md)。

**环境要求**：Go 1.27+。验收对象是 [mygo-antdesign](https://github.com/lishuangquan1987/mygo-antdesign)（放在本仓库旁边 `../mygo-antdesign`），但任何 mygo 项目都可以。下面的命令在 PowerShell 里直接可跑（Windows；macOS/Linux 相同，把路径换一下）。

---

## 一、mygo-preview：真实渲染

### 1. 五分钟跑起来

```powershell
# 编译工具（一次性）
go build -o .bin/mygo-preview.exe ./cmd/mygo-preview

# 预览一个真实项目（Gallery，100 个控件页）
.bin\mygo-preview.exe -open=false -addr 127.0.0.1:5180 ..\mygo-antdesign
```

输出里会有一行 `预览地址  http://127.0.0.1:5180/`，浏览器打开它即可。**改项目里的任何 `.go` 文件保存**，页面自动更新，不用刷新浏览器。

第一次跑某个项目时工具要编译宿主和项目（Gallery 约 6–10 s）；之后保存走三条路径，外加一条编辑器驱动的预编译：

| 改动 | 延迟 | 说明 |
|---|---|---|
| 设计期字面量（改按钮文字、颜色字符串、数字、布尔值，任意长度） | **~0.2–0.5 s** | 运行中的宿主换一张值表并原地重建视图树：不编译、不重启，状态不丢。带 `-hotvalues=false` 可关闭改写 |
| 注释/空白改动 | 不重载 | 词法流一致，直接记下快照继续 |
| 逻辑/结构改动（新语句、新变量、新函数…） | **取决于 go build**（Gallery 改一个示例包约 8 s，其中工具自身只占 ~1.7 s） | 重编译换进程；改的是编辑器里的**未保存缓冲**时，扩展在后台先编译（`mygoPreview.prebuildUnsaved`，默认开），保存瞬间直接换上缓存好的宿主（实测 0.7–2 s，含换进程） |
| 主题文件（`-theme` 指定的） | ~10 ms | 原地重建视图树（宿主日志打在 stderr） |
| 其它任何代码 | **取决于 go build** | 重编译换进程；编译中浏览器顶部显示"构建中"，编译失败旧画面继续服务并显示错误（含语法错误；修复后自动清除）。日志 `重建完成` 行按阶段报时间，工具自身的准备/插桩/换进程合计约 1.7 s |

### 2. 常用参数

```powershell
.bin\mygo-preview.exe [参数] <项目目录> [<项目目录2> ...]
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `-addr 127.0.0.1:5180` | 同左 | 监听地址；`:0` 表示让系统挑空闲端口（多项目推荐） |
| `-open=false` | 自动开浏览器 | 不抢焦点（脚本/演示时用） |
| `-w 1280 -h 800` | 项目自己的 WindowOptions | 窗口尺寸（DIP） |
| `-theme theme.json` | 无 | 监听一个配置/主题文件，改它就地热重建（~10 ms，状态不丢）。**相对路径是相对项目根**，不是相对你运行命令的目录；跨目录时建议写绝对路径 |
| `-pkg ./gallery` | 自动探测 | 指定预览哪个包 |
| `-view Basic` | 自动探测 | 指定视图函数名 |
| `-list` | 无 | 列出项目里所有可预览的视图（JSON：name/pkg/file/line/kind/isMain/recv，以及可直接交给 `/api/view` 的 key），然后退出。编辑器插件用它把"当前打开的文件"映射到"要预览的视图"，再拼 `-pkg/-view` 启动 |
| `-mode lib` | auto | 目标不是 `package main` 时强制按库处理 |
| `-shots 目录 -pages "Button,Card"` | 无 | 启动后逐页点击截图（巡检/基线用） |
| `-hotvalues=false` | 开 | 关闭设计期字面量改写（对照像素/排查兴趣时用；默认的预编译缓存也依赖它） |

**多项目**：位置参数给多个目录即可，端口自动递增，浏览器页面顶部的下拉框可以互相切换：

```powershell
.bin\mygo-preview.exe -open=false -addr 127.0.0.1:5180 ..\mygo-antdesign testdata\v1app
# → 5180 是 Gallery，5181 是 v1app
```

**只预览一个视图**（设计期你只关心正在做的那个 View）：

```powershell
# 先列出所有可预览的视图（JSON，含声明文件路径）
.bin\mygo-preview.exe -list ..\mygo-antdesign

# 只预览某一个视图
.bin\mygo-preview.exe -open=false -pkg ..\mygo-antdesign\samples\button -view Basic ..\mygo-antdesign
```

**状态保持**：每次重编译会重启宿主进程。工具自动记住你的导航路径（通过侧栏/页签的文字点击），新宿主启动时按序重放，回到你正在编辑的页面（日志显示 `back on the view you were editing: replayed N click(s)`）。应用也可以实现 `SaveState/LoadState` 接口做完整状态还原（表单、滚动位置等），实现则用、不实现则只做页面级还原。

**主题热重建**：给项目里放一个 JSON 文件（内容随意，改了就生效），启动时用 `-theme` 指向它：

```powershell
# 在项目根放一个 theme.json（相对路径相对项目根）
'{ "gap": 12 }' | Set-Content ..\mygo-antdesign\theme.json
.bin\mygo-preview.exe -open=false -addr 127.0.0.1:5180 -theme theme.json ..\mygo-antdesign
# 现在把 theme.json 里的 12 改成别的值保存 → ~10ms 内页面更新，不用编译
```

### 3. 在浏览器里做什么

- 鼠标移动有 hover 反馈、点击、拖动、滚轮、文本输入、键盘 —— 与真实窗口一致
- 顶部工具栏：**重建**（页面主动请求重编译）、深色模式、缩放、自适应/1:1
- 顶部下拉：多项目时切换到另一个正在跑的预览
- 编译失败：旧画面继续服务，页面顶部横幅显示编译错误

### 3.5 聚焦视图与整应用

从编辑器切换到某个视图（`-at`/CodeLens/自动跟随）时，预览**自动聚焦到内容**：窗口收缩到内容的包围盒（+32px 边距，两轮收敛以适应重排），页面把内容渲染成居中的白色卡片——一个按钮就是一张按钮卡片，不再是 1280×800 画布角落里的一小块。

工具栏的**整应用**按钮随时切回完整应用程序（应用自己的主视图与请求的窗口尺寸），两个模式一键往返。尺寸下拉的"应用默认"始终显示应用真实请求的尺寸（由宿主提供），不受聚焦影响。

### 4. 它到底动了项目的什么

**什么都不动。** 所有生成物在 `<项目>/.mygopreview/`（点开头，Go 工具忽略它）：

- `preview.mod` / `preview.sum` — 项目 go.mod 的私有副本（加宿主依赖），构建时用 `-modfile` 指过去
- `app/` — 生成的预览入口 + 改写过的 main.go 副本，构建时用 `-overlay` 指过去
- `hostlib/` — 宿主的私有 vendor 副本（按项目 mygo 世代选 driver）
- `session.json` — 预览地址/尺寸/pid，IDE 插件靠它找到预览
- `preview.exe` — 当前服务的宿主
- `inst/`、`sites.json` — 字面量改写的 overlay 副本与站点清单（`-hotvalues` 开时存在）
- `prebuild/` — 编辑器未保存缓冲的预编译缓存（最多 4 份，自动清理）

删除整个 `.mygopreview/` 目录即完全清理。**Ctrl+C 停止工具时宿主一起退**（看门狗），不留孤儿进程占端口。

### 5. 停止

运行窗口里 Ctrl+C。如果工具被强杀，宿主读到 stdin EOF 也会自行退出；万一残留（报 `port already in use`），按 `session.json` 里的 `pid`/`manager` 杀掉即可。

---

## 二、mygo-frame：静态线框站

### 1. 跑起来

```powershell
# 生成线框站（不编译项目，约 4–6 s）
go run ./cmd/mygo-frame -project ..\mygo-antdesign

# 生成并起一个静态服务器
go run ./cmd/mygo-frame -project ..\mygo-antdesign -serve 127.0.0.1:7780
```

浏览器打开 `http://127.0.0.1:7780/`：左侧是全部 355 个视图页的目录（按包分组），右侧 iframe 显示当前页。

### 2. 它能显示什么

- **布局与样式**：mygo 原生 Element API 与 CSS 一一对应，flex/间距/圆角/颜色按源码翻译
- **组件**：ant 组件按映射表渲染（Button/Tag/Input/Card/Collapse/Steps/Tabs/Timeline…），未映射的显示虚线占位并计入页脚覆盖率
- **状态与交互**：`ui.Local` 状态单元被编译进页面 —— 按钮真的能点（`OnClick` → `*saved = true`）、`if *saved` 分支真的会切换、输入框双向绑定、`fmt.Sprintf("%d 次", *n)` 的文字跟随状态。当前 356 页里 66 页有这类活的行为
- **诚实规则**：编译不了的表达式显示 `«表达式»` 占位，**绝不发明运行时值**；页脚报告精确覆盖率（每个调用都有归属）

### 3. 参数

```
go run ./cmd/mygo-frame [参数]
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `-project .` | 当前目录 | 目标 mygo 项目（module 目录） |
| `-pattern ./...` | `./...` | 分析哪些包 |
| `-out` | `<project>/.mygopreview/frame` | 输出目录 |
| `-title` | 项目目录名 | 站点标题 |
| `-serve 127.0.0.1:7780` | 无 | 生成后起静态服务器 |
| `-check` | false | 生成后逐页对比线框与真实 UI 的可见文本（见下） |

**注意**：mygo-frame 只支持 `func(*ui.Context)` 形状的视图（mygo v0.x 与 ant 项目的写法）。项目如果用 mygo v1 的方法视图，页面会明确提示"没有发现 func(*ui.Context) 视图"——那种项目请用 mygo-preview。

### 4. `-check`：线框 vs 真实 UI 逐页校验

```powershell
go run ./cmd/mygo-frame -project ..\mygo-antdesign -check
```

在目标项目里生成一次性 runner，用 `ui.Tester` 真实渲染每个视图，对比每页可见文本，写出 `.mygopreview/frame/check-report.md`。这是保真度的度量工具：**"线框错误"列必须为 0**（凭空出现的文本才是翻译错误），"真实缺失"列属于动态数据属已知边界。

---

## 三、怎么选

| 场景 | 用 |
|---|---|
| 正在设计布局/交互，频繁改代码 | **mygo-preview**（0.2–0.5 s 字面量 / 未保存即预编译的代码，像素级） |
| 要验收、截图基线、视觉走查 | **mygo-preview**（渲染的就是真实控件） |
| 一次看完全部页面、发给没装 Go 的同事 | **mygo-frame**（纯静态站，双击 index.html 也行） |
| 项目用 mygo v1 方法视图 | **mygo-preview**（mygo-frame 不支持该形状） |
| 日常两个都开着 | 完全可以：端口不同、互不干扰 |

---

## 三点五、Zed 集成：光标到哪个 View 就预览哪个

仓库自带 `.zed/tasks.json`（项目任务）。工作流：

1. **启动一次预览**：`alt-shift-p`（或 task 面板选 "mygo: preview project"）——预览服务常驻，浏览器打开 `http://127.0.0.1:5180/`，**这个页面之后一直不用动**
2. **光标停在任何 view 函数里**，按 `alt-p` → 预览**进程内切换**到那个视图（~10 ms，不编译不重启，浏览器页面自动刷新画面）
3. **正常改代码保存**：热重载管线照常工作（字面量 0.2–0.5 s 值热更新；结构改动重编译，VSCode 里还会用上未保存预编译的缓存），且**重编译后自动回到你正在编辑的视图**，不再跳回主页

键绑定在全局 keymap（`%APPDATA%\Zed\keymap.json`，Zed 只读全局键位；若已有自定义键位请把 bindings 块合并进去）：

```json
[
  {
    "context": "Workspace",
    "bindings": {
      "alt-p": ["task::Spawn", { "task_name": "mygo: preview this view" }],
      "alt-shift-p": ["task::Spawn", { "task_name": "mygo: preview project" }]
    }
  }
]
```

背后的机制（命令行同样可用）：

```powershell
# 列出全部可预览视图（JSON：name/pkg/file/kind）
.bin\mygo-preview.exe -list ..\mygo-antdesign

# 光标所在行 → 解析视图 → 进程内切换（不编译）
.bin\mygo-preview.exe -at ..\mygo-antdesign\samples\button\demo.go -line 108
# → previewing button.Basic (7ms)
```

切换的三级策略：本包注册视图（`/api/view`，进程内）→ 按标签导航（`/api/click`，应用自己的侧栏）→ 明确报错。生成入口会注册同模块所有包的函数视图（Gallery：359 个），方法视图通过预览时构造的实例引用。

---

## 三点六、VS Code 扩展：打包并安装到本机

扩展在 `vscode-ext/`，是一层没有任何第三方依赖的 CommonJS 壳；真正干活的是 `mygo-preview` 工具，它的二进制随扩展一起打进 `.vsix`。所以**装扩展的人不需要为了装扩展去装 Go**：扩展第一次使用时把工具释放到 `%LOCALAPPDATA%\mygo-preview\bin\` 再运行（第一次预览某个项目时要编译那个项目，这一步用的是本机的 Go）。

### 1. 准备

- Go：编译随包的工具
- Node.js **22 或更高**：运行打包工具 `@vscode/vsce`（它当前要求 Node ≥ 22），不需要全局安装
- VS Code，并且 `code` 命令可用。终端里执行 `code --version` 没有反应时，在 VS Code 的命令面板里执行 *Shell Command: Install 'code' command in PATH*

### 2. 打包

在仓库根目录：

```powershell
# 1) 编译随包的工具。文件名必须是 mygo-preview-<GOOS>_<GOARCH>，Windows 上再加 .exe，
#    扩展按这个规则查找（见 vscode-ext/extension.js 的 goPlatform()）
go build -o vscode-ext/bin/mygo-preview-windows_amd64.exe ./cmd/mygo-preview

# 2) 打成 .vsix（第一次运行会自动下载 @vscode/vsce）
npm run package --prefix vscode-ext
# → vscode-ext\mygo-preview-0.3.1.vsix（约 12 MB，里面是 22 MB 的工具二进制）
```

- 版本号来自 `vscode-ext/package.json` 的 `version`，也是 `.vsix` 文件名的一部分。发新版先改它：扩展把工具安装为 `mygo-preview-<版本>.exe`，旧版本的预览还在运行时，新版本不会因为文件被占用而覆盖失败。
- macOS / Linux 把第 1 步的输出名换成 `mygo-preview-darwin_arm64`、`mygo-preview-darwin_amd64`、`mygo-preview-linux_amd64` 等（不带 `.exe`），必要时先设置 `$env:GOOS`、`$env:GOARCH`。仓库里提交的只有 `windows_amd64` 这一份。
- `.vsix` 不入库（`.gitignore` 已忽略 `vscode-ext/*.vsix`）。

### 3. 安装到本机 VS Code

任选一种：

```powershell
# 方式一：命令行
code --install-extension vscode-ext\mygo-preview-0.3.1.vsix
```

方式二：在 VS Code 的扩展面板点右上角的 `⋯` → *从 VSIX 安装…*（*Install from VSIX…*），选中 `vscode-ext\mygo-preview-0.3.1.vsix`。

装完后执行一次 *Developer: Reload Window*（或重启 VS Code）。确认已装上：

```powershell
code --list-extensions --show-versions
# → mygo.mygo-preview@0.3.1
```

### 4. 使用

打开一个 mygo 项目（文件夹里有 `go.mod` 且依赖 mygo）：

- 预览默认自动启动（`mygoPreview.autoStart`），面板停靠在编辑器旁边；工具第一次使用时才从扩展里释放出来
- `alt+shift+p` 启动或显示预览，`alt+p` 预览光标所在的视图；每个视图函数上方还有一个 `Preview`（眼睛图标）按钮
- 需要调整时改设置：`mygoPreview.addr`（地址）、`mygoPreview.autoFollowCursor`、`mygoPreview.autoStart`、`mygoPreview.prebuildUnsaved`，或用 `mygoPreview.toolPath` 指向你自己编译的工具

升级：改版本号 → 重新打包 → 再执行一次安装命令（覆盖安装，设置保留）。卸载：`code --uninstall-extension mygo.mygo-preview`。

### 5. 常见问题

| 现象 | 处理 |
|---|---|
启动预览时提示 *the extension package is missing its bundled tool* | `.vsix` 里没有当前平台对应的 `bin\mygo-preview-<GOOS>_<GOARCH>`：先做第 2 步的第 1 条再打包；或设置 `mygoPreview.toolPath` 指向一个已有的工具 |
面板空白，或状态栏一直显示 `mygo: building…` / `mygo: offline` | 看 *输出* 面板的 `mygo preview` 通道，以及 `%TEMP%\mygo-preview-ext.log`；编译错误会显示在状态栏（`mygo: build error`）和预览页面顶部的横幅里 |
`npm run package` 报 Node 版本不够 | `@vscode/vsce` 要求 Node.js ≥ 22，`node -v` 确认后升级 Node |
想在别的机器上离线安装 | 把 `.vsix` 文件拷过去，用同样的安装命令即可；它不联网、不需要 Go |

---

## 四、验收（改代码前先跑，改完再跑）

```powershell
go build ./... ; go vet ./... ; go test ./...

# 两代 mygo 的端到端验收（三套样例）
python scripts/sh.py scripts/verify-compat.sh

# 交互验收：一次点击只加一次、hover 重绘、空闲不刷帧、滚轮
python scripts/sh.py scripts/verify-interact.sh

# 预览页真浏览器验收（无头 Edge + CDP）
node scripts/verify-browser.mjs --fresh

# 线框页真浏览器验收（点击/输入按 Go 语义生效）
node scripts/verify-frame.mjs

# 改动→可见延迟基准（text / code 两档）
python scripts/bench_reload.py ..\mygo-antdesign both
```

> Windows 上仓库的 bash 脚本用 `python scripts/sh.py <脚本>` 代跑（它调用 Git 自带的 bash）。

---

## 五、排错

| 现象 | 处理 |
|---|---|
| `port already in use` | 上一个宿主还活着：按 `<项目>/.mygopreview/session.json` 里的 `pid`/`manager` 杀进程 |
| 改了文件没反应 | 等一下；如果反复出现，用 `$env:MYGO_PREVIEW_VERBOSE='1'` 重跑工具看退回原因 |
| 构建失败但代码没错 | 杀毒在扫刚写出的 exe：工具会自动重试（最多 25 s）；持续失败看页面横幅里的编译错误 |
| mygo-frame 提示"没有发现 func(*ui.Context) 视图" | 项目是 mygo v1 方法视图形状，用 mygo-preview |
| 提示"发现 (app).view … 实例由 Run() 构建" | **结构性边界**：视图方法私有、app 实例在 `Run()` 里组装（单实例锁/WhenReady/播放器等），预览入口拿不到实例。Gallery 这类"有 `NewApp()` 构造器 + `(*T).View` 方法"的项目才能预览。请用 `mygo dev` 验证真机行为；若想让项目可预览，把 app 构建暴露成导出构造函数（如 `func NewApp() *App`）并把视图做成 `(*App).View(c *ui.Context)` |
| 页面坐标错位/点不到 | 工具栏里核对缩放比例；页面尺寸以 `/api/stats` 的 `w/h/scale` 为准 |
