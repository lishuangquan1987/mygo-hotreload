# mygo-hotreload

mygo（Go 原生 UI）项目的两个开发工具：**静态线框**（不编译项目，秒级出 HTML）与
**实时预览**（编译项目，像素级真）。都适用于任何 mygo 项目。

---

## 一、静态线框：`mygo-frame`（新增）

分析每个 `func(*ui.Context)` 的调用树，翻译为 HTML——**不编译、不链接**。

### 快速入门

```bash
cd mygo-hotreload
go run ./cmd/mygo-frame -project ../mygo-antdesign                     # 生成线框站点
go run ./cmd/mygo-frame -project ../mygo-antdesign -serve 127.0.0.1:7780   # 起服务预览
go run ./cmd/mygo-frame -project ../mygo-antdesign -check              # 逐页与真实 UI 校验
```

产物在 `<项目>/.mygopreview/frame/`：`index.html`（侧栏 367 个视图函数 + 覆盖率页脚）、
`pages/*.html`（每视图一页）、`check-report.md`（逐页差异报告）。

### 校验结果（antdesign 实测）

| 页面结论 | 数量 |
|---|---|
| ✓ 全部文本命中 | 66 |
| △ 动态文本/代码块（线框显示 `«表达式»` 占位，如日历 95 个日期格） | 289 |
| ✗ 真正的翻译错误 | **0** |
| 缺页 | 0 |

### 覆盖模型（每个调用都有归属，页脚精确分桶）

```
组件调用 1430 = 已渲染 1430（专用映射 + 签名驱动）+ 非视觉跳过 318（返回值不是 ui.Element）
样式方法 2455 = CSS 1131 + 非视觉忽略 1324（行为/无障碍方法）
覆盖 100%
```

### 原理（四层）

1. **分析**：`go/packages` 载入 app 包（依赖保持编译态）——装载 5 s、走树 <1 s；
   依赖的导出数据可缓存，二次分析 <1 s。
2. **走树**：builder 链（`row := ui.Row(c).Gap(8)`）、`Children(func(){…})` 后挂子树、
   同包函数递归（`View → pageColumn → …`，`visiting` 防环）、if/for/switch 变成带
   源码标签的块（`if g.dark`）、`ui.Local` 等状态工厂跳过。
3. **翻译**：mygo 原生 `ui.Element` 有 **356 个方法 ≈ CSS 属性面**
   （AlignItems/Justify/Gap/Padding/Radius/Grid/LinearGradient/Shadow/…），
   `internal/frame/style.go` 建映射表；组件库（ant）是扩展包（`comp.go` 的 `applyAnt`）。
   样式**不是字面量而是公式**——`Space(n)=n*4`、`ControlHeight=Space(8)`、
   `PaddingX=Space(4)-1`——`evalExpr` 在分析期算成具体值。
4. **校验**：`-check` 在目标项目内生成一次性 runner，逐页真实渲染导出 `Texts()`，
   与线框 HTML 文本逐页对比；`go:embed` 代码行通过"项目源文件行集合"确定性排除。

### 诚实边界

- 运行时状态不求值：条件分支以源码标签呈现，动态文本显示 `«表达式»`；
- 字体度量与真机有细微差（可用 `@font-face` 加载同一套 TTF 缩小）；
- 复杂交互逻辑不执行——这是**评审级线框**，像素级请用下面的实时预览。

---

## 二、实时预览：`mygo-preview`（像素级真）

给 [mygo](https://github.com/egoist/mygo)（用 Go 写原生 UI）做的**设计期预览器**：指向任意 mygo 项目，浏览器里就是真实界面——鼠标移上去会变色、能滚、能点、能打字；改一行代码界面跟着变，不用开窗口、不用打包 app。

<p align="center">
  <img src="assets/gallery/browser-page.png" width="780" alt="浏览器里的预览页：工具栏 + canvas 渲染的真实界面 + 状态栏">
</p>

- 跑的就是你的 `View`：像素来自 `ui.Tester` 在 CPU 上的光栅化，不是另写一套 HTML。
- 输入真的进控件：hover / 按下 / 拖动 / 滚轮 / 键盘全部映射到元素树。
- 项目零改动：生成物全在 `.mygopreview/`（点开头，go 工具忽略），靠 `-overlay` + `-modfile` 生效。
- 两代 mygo 都支持：`v0.x`（`View(c *ui.Context)`）与 `v1.x`（`View()`），自动识别。

---

## 目录

1. [五分钟跑起来](#五分钟跑起来)
2. [能预览哪些工程](#能预览哪些工程)
3. [在浏览器里怎么用](#在浏览器里怎么用)
4. [命令行参数](#命令行参数)
5. [HTTP 接口](#http-接口)
6. [同时预览多个项目](#同时预览多个项目)
7. [热重载的三层](#热重载的三层)
8. [逐页巡检与截图](#逐页巡检与截图)
9. [生成物、清理与多实例](#生成物清理与多实例)
10. [排错](#排错)
11. [原理](#原理)
12. [局限](#局限)
13. [路线图：做成 IDE 插件](#路线图做成-ide-插件)
14. [测试与验收](#测试与验收)
15. [仓库结构](#仓库结构)

---

## 五分钟跑起来

**环境**：Go ≥ 1.27、任意现代浏览器。Windows / macOS / Linux 均可，无 CGO、无窗口系统、无 GPU。

```bash
# 1. 编译工具（一次）
git clone https://github.com/lishuangquan1987/mygo-hotreload
cd mygo-hotreload
go build -o mygo-preview.exe ./cmd/mygo-preview     # macOS/Linux: -o mygo-preview

# 2. 指向你的项目（包目录或仓库根都行）
./mygo-preview.exe E:/path/to/your-mygo-app

# 3. 打开它打印的地址（默认 http://127.0.0.1:5180/）
```

启动输出长这样：

```
mygo-preview: E:\Project2026\mygo-antdesign\gallery (./gallery)
  view:      (*Gallery).View   (mygo v0 API)
  entry:     ./.mygopreview/app
  window:    1280x800 DIP   "mygo-antdesign Gallery dev"
  built in 3.7s

  预览地址  http://127.0.0.1:5180/
  改动即生效；关闭这个窗口（Ctrl+C）预览就停止。
```

> **地址只在工具运行时有效。** 关掉终端 / Ctrl+C / 结束进程后，浏览器刷新只会得到 `ERR_CONNECTION_REFUSED`（`127.0.0.1 拒绝连接`）——不是坏了，是服务没了。重跑上面的命令即可。

### 第一次交互，试这五件事

| 动作 | 应该看到 |
|---|---|
| 鼠标在侧栏上下扫 | 整行变 hover 底色（控件自己画的） |
| 滚轮在内容区滚 | 卡片流滚动，侧栏跟着 ScrollIntoView |
| 点侧栏换页 | 右侧整体切换，面包屑更新 |
| 点页面里的按钮 / 开关 / 分段控件 | 立刻响应；开关真的切换（只切一次） |
| 点搜索框打字 | 侧栏实时过滤 |

---

## 能预览哪些工程

工具靠 AST 找"视图"，不靠约定文件。四种形态：

| 形态 | 视图长什么样 | 入口怎么来 |
|---|---|---|
| **A. 窗口应用（最常见）** | `func (g *Gallery) View(c *ui.Context)` + `func NewGallery() *Gallery` | 入口注入到 `<pkg>/zz_preview_entry.go`，`main.go` 被 overlay 改写 |
| **B. 窗口应用（函数视图）** | `func AppView(c *ui.Context)` 或 `func AppView()` | 同上，直接当 `View` 传入 |
| **C. 视图库（无 main 包）** | 包里有 `View` 方法 / 函数，但没有 `func main` | 生成 `.mygopreview/lib/main.go` import 你的包 |
| **D. 多视图同包** | 一个包里有多个候选 | 默认最高分；用 `-view Name` 指定 |

**视图探测规则**（`cmd/mygo-preview/project.go`）：

1. 优先 `func (r *T) View(...)`，其次导出函数带 `*ui.Context`，最后是无参且函数体里构建 `ui.*` 的导出函数；
2. 视图签名必须是"无参"或"单个 `*ui.Context`"；
3. 方法视图需要构造函数 `func NewT() *T`（找不到则退回 `&T{}`，要求类型导出）；
4. 包必须是**非 main** 或 **main**，两者都行——main 包走 overlay，普通包走 wrapper。

找不到时用参数指定：

```bash
./mygo-preview.exe -pkg ./gallery -view View ./            # 指定包与方法
./mygo-preview.exe -pkg ./ui -view AppView ./              # 指定包与函数
```

**两代 mygo 自动识别**：工具读 `go list -m` 拿到 mygo 源码目录，嗅探 `ui.NewTester` 的签名（`func(c *Context)` + int 尺寸 ⇒ v0.x；`func()` + float32 ⇒ v1.x），然后只 vendor 匹配的那个驱动。项目里 `replace` 到本地 mygo 也能正确识别。

---

## 在浏览器里怎么用

页面由三块组成：顶部工具栏、中间的 `<canvas>`（渲染真实界面，默认等比缩放到窗口）、底部状态栏（帧耗时 / 像素尺寸）。

### 鼠标与键盘

| 输入 | 映射到控件的行为 |
|---|---|
| 移动 | 悬停（hover 变色、光标形状跟着改：pointer / text / ew-resize…） |
| 按下-拖动-抬起 | 拖动：滑块、滚动条、可拖拽区域；拖到画布外也保持捕获 |
| 单击 | 一次激活（只发按下+抬起，不发第二次 click） |
| 滚轮 | 内容滚动（`dx/dy` 像素级，触控板横向也支持） |
| 可打印字符 | 输入到焦点控件（输入框、密码框、富文本） |
| 方向键 / Enter / Esc / Tab / Home / End / PageUp / PageDown / F1–F12 | 原样传给控件 |
| Ctrl / Shift / Alt / Cmd + 字符 | 组合键（如 Ctrl+A、Cmd+Z） |
| `r` | 重建视图树（不重新编译，保留进程） |

### 工具栏

| 控件 | 作用 |
|---|---|
| 尺寸下拉 | `应用默认` / 桌面 1280×800 / 窄桌面 1024×720 / 平板 820×1180 / 手机 390×844 |
| `自适应` ↔ `1:1` | 等比缩放到窗口 / 按真实像素显示（超出可滚动） |
| `暗色` ↔ `亮色` | 切换系统明暗（控件跟随 `Theme`） |
| `1×` ↔ `2×` | 渲染倍率；2× 更清晰但光栅化成本 ×4 |
| `重载` | 同 `r`：进程内重建视图树 |

### 状态栏

- `帧 10ms · #42`：这一帧从请求到上屏的耗时 + 帧序号。
- `1280×800 px`：当前渲染分辨率。
- 编译失败时，顶部会出现红色横幅，**旧的可用版本继续服务**，不会白屏。

---

## 命令行参数

```bash
mygo-preview [flags] [project-dir ...]
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `project-dir …` | `.` | 一个或多个项目目录（内部向上找 `go.mod`）；多于一个即进入多项目模式 |
| `-pkg` | 自动 | 要预览的包目录（相对模块根） |
| `-view` | 自动 | 视图函数 / 方法名 |
| `-addr` | `127.0.0.1:5180` | 监听地址；写 `127.0.0.1:0` 让系统挑端口（地址见启动输出与 `session.json`） |
| `-w` / `-h` | 读 `WindowOptions` | 覆盖预览窗口尺寸（DIP） |
| `-title` | 读 `WindowOptions` | 浏览器标题 |
| `-theme` | 无 | 监听一个 JSON/样式文件：改动后**进程内重建**（毫秒级，状态不丢） |
| `-open` | `true` | 是否自动打开浏览器；`-open=false` 适合被 IDE / CI 拉起 |
| `-shots` + `-pages` | 无 | 逐页巡检：点完这些标签并把每页存成 PNG |
| `-mode` | `auto` | `auto` / `lib`（强制当视图库）/ `design`（解释源码，实验） |
| `-hostlib` | 本仓库路径 | 覆盖宿主包路径，一般不用动 |

常用组合：

```bash
# 换端口 + 手动开浏览器
mygo-preview.exe -addr 127.0.0.1:5210 -open=false ./gallery

# 固定成手机尺寸看响应式
mygo-preview.exe -w 390 -h 844 ./gallery

# 样式热替换：改 theme.json 不重编
mygo-preview.exe -theme theme.json ./gallery
```

---

## HTTP 接口

预览本身是个 HTTP 服务，所有能力都能脚本化（IDE 插件就是这些接口的壳）。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/` | 预览页面（canvas + 工具栏） |
| GET | `/frame.png?since=N` | 当前帧 PNG；无变化返回 `204`。响应头：`X-Frame`、`X-Cursor`、`X-Raster-Ms`、`X-Encode-Ms` |
| GET | `/frame.raw?since=N` | 当前帧原始 RGBA；无变化返回 `204`。响应头：`X-W`、`X-H`、`X-Frame`、`X-Cursor` |
| POST | `/api/input` | 输入事件，见下 |
| GET | `/api/click?text=Table` | **按标签点击**：自动滚动找到可达实例再点 |
| GET | `/api/find?text=Table` | 标签矩形 `{found,x,y,w,h}`（DIP） |
| GET | `/api/texts` | 当前帧所有可见文案（`{"texts":[…]}`） |
| GET | `/api/stats` | 窗口 `w/h/scale`、`frame`、`buildErr`、`reloads`、`uptime` |
| POST | `/api/reload` | 进程内重建视图树，返回耗时 |
| POST | `/api/builderr` | 工具内部用：把编译错误推到横幅 |

`/api/input` 的 `kind`：

```jsonc
{"kind":"pressedown","x":142,"y":220,"mods":["shift"]}
{"kind":"pressup","x":142,"y":220}
{"kind":"move","x":100,"y":200}
{"kind":"scroll","x":600,"y":400,"dx":0,"dy":-120}
{"kind":"type","text":"a"}
{"kind":"keydown","key":"Enter","mods":["ctrl"]}
{"kind":"keyup","key":"Enter"}
{"kind":"dark","dark":true}
{"kind":"resize","w":390,"h":844}
{"kind":"scale","dx":2}
```

例子：

```bash
# 取一帧
curl -s -o shot.png http://127.0.0.1:5180/frame.png

# 点侧栏的 Table
curl -s -G --data-urlencode "text=Table" http://127.0.0.1:5180/api/click

# 滚动内容区
curl -s -X POST -d '{"kind":"scroll","x":600,"y":400,"dy":400}' http://127.0.0.1:5180/api/input

# 看有没有编译错误
curl -s http://127.0.0.1:5180/api/stats | grep -o '"buildErr":"[^"]*"'
```

---

## 同时预览多个项目

项目不是启动时锁死的。给几个目录就预览几个：

```bash
./mygo-preview.exe ../mygo-antdesign ../my-other-app testdata/v1app
```

```
mygo-preview: 3 projects
[mygo-antdesign] mygo-preview: .../gallery (./gallery)
[v1app]         mygo-preview: .../v1app (.)
  [mygo-antdesign]预览地址  http://127.0.0.1:5180/
  [v1app]预览地址  http://127.0.0.1:5181/
```

- **端口**：`-addr 127.0.0.1:5180` 时按顺序 5180、5181、5182…；写 `-addr 127.0.0.1:0` 则每个都由系统分配。
- **各自独立**：每个项目有自己的 `.mygopreview/`、自己的构建、自己的宿主进程和自己的状态；改 A 的代码只重建 A。
- **页面切换**：每个预览页顶部有项目下拉框（`mygo-antdesign（当前）`），选另一个就跳过去——目标项目保持着你上次离开时的界面状态。

<p align="center">
  <img src="assets/gallery/project-switcher.png" width="760" alt="标题右侧是项目下拉框：两个项目同时在跑，点一下切换">
</p>
- **分开启动也行**：`mygo-preview A` 和 `mygo-preview B` 在两条命令里各跑一个，效果一样；下拉框靠的是机器级的登记表，与"谁先启动"无关。
- **停止**：多项目模式下停一次就停全部（同一个工具进程管着它们）；想单独停某个项目就单独启动它。

切换器读的是宿主上的 `/api/workspace`，数据来自登记表：

```
%LocalAppData%\mygo-preview\previews\   (Linux: ~/.cache/mygo-preview/previews)
  <项目路径哈希>.json   {project, url, pid, name, …}
```

每个宿主启动时写自己的一条、退出时删掉；列表还会对每条 `/api/ping` 探一下，**已经死掉的预览不会出现在下拉框里**。环境变量 `MYGO_PREVIEW_REGISTRY` 可以换目录（测试用）。

> 同一个项目起第二个实例会撞 `preview.exe`，工具会明确报错并提示先停掉旧的那个（`session.json` 里有 `manager` pid）。

## 热重载：按 `r` / 点「重建」到底发生了什么

先说清楚一件容易被误会的事：**`r` 不是"重画一下"，它要的是"把我改的代码拿进来"**。所以它有两档：

| 你改了什么 | `r` 做了什么 | 实测（Gallery，1280×800） |
|---|---|---|
| 只改了 `theme.json` / 外部数据 | 宿主重读文件 + 重建视图树 | **31 ms**，状态不丢 |
| 改了一个字符串、**字节长度不变** | 直接把新字面量写进运行中的进程镜像，再重建视图树 | **~0.7 s**，状态不丢（见下） |
| 改了 `.go`（哪怕只改一个按钮文字） | 重新编译这个包 → 换 exe → 重启宿主 | **5.0–6.7 s**（准备 11 ms + 编译链接 5–6.6 s） |
| 什么都没改 | 不编译，直接原地重建视图树 | **56 ms**，状态不丢 |
| 代码写错了 | 顶部红条显示编译错误，**上一个可用版本继续服务** | 立即 |

界面上能看到状态：`已就绪` / `编译中…` / `有编译错误`，终端里也会打一行

```
  重建完成 6.639s（准备 11ms + 编译链接 6.629s）
```

### 为什么改一个字也要 5 秒

这是 Go 的物理限制，不是没做优化。实测拆开看：

- 一次改动的构建里 **编译 0 个包**（缓存命中），但 **链接执行了 3 次**——Go 没有增量链接，主程序每次都要重新链；
- 这个 app 链接出来是 **28 MB**，链接本身约 **3.4 s**，再算上换文件、杀旧进程、起新进程，端到端 5–6.6 s（机器负载不同，波动明显）；
- 对照：一个 `package main; func main(){}` 链接 ~0.1 s，一个空 mygo app（`testdata/v0app`）也要 **3.8 s**——**“链接 mygo 运行时”是地板**，和你的界面多大基本无关。

工具侧能省的是别的部分：准备阶段从 ~300 ms 压到 **12 ms**（宿主 vendor 结果按来源哈希缓存，不再每轮 `go list -m` 与重写 7 个文件）；没改动时干脆不编译（56 ms）。

### 改一个词：“就地替换”，不重编译

只改文案（"默认按钮" → "普通按钮"）时，工具会认出这是**唯一一处字符串字面量变化且字节长度相同**，于是把这个字面量在运行中进程的镜像里直接改写，再重建视图树：

```
  文字已就地替换「默认按钮」→「普通按钮」50ms（2 处，未重编译）
```

实测从保存到页面出现新文案 **733 ms**（其中包含 150 ms 轮询 + 150 ms 防抖），`上一步的状态原样保留`。同一个字面量在镜像里出现几处就改几处——例如 gallery 用 `go:embed` 把示例源码也编了进去，代码块里的同一段文字会一起变。

边界很明确，越界就自动退回重编译：

| 情况 | 行为 |
|---|---|
| 一处字符串、字节长度不变 | 就地替换（~0.7 s，保状态） |
| 字符串变长/变短（如加一个汉字） | 重编译（5–6.6 s）——长度被编进了机器码 |
| 改了结构/逻辑/多个字面量 | 重编译 |
| 同一字面量在镜像里出现 >32 次 | 重编译（避免把整个界面刷掉） |
| 非 Windows | 重编译（该能力目前只在 Windows 实现） |

### 想要改代码还保状态：两个方法

默认情况下重编译会重启进程，**状态归零**。如果你的界面状态值得保留，给视图的持有者加两个方法即可（`mygo-preview` 会在杀旧进程前要一份快照，新进程启动时交还）：

```go
func (g *Gallery) SaveState() ([]byte, error) {
	return json.Marshal(map[string]any{"page": g.selected, "dark": g.dark, "query": g.query})
}

func (g *Gallery) LoadState(b []byte) error {
	var st struct {
		Page  string `json:"page"`
		Dark  bool   `json:"dark"`
		Query string `json:"query"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	g.selected, g.dark, g.query = st.Page, st.Dark, st.Query
	return nil
}
```

两个字的方法都**可选**：不实现就维持"重编译=冷启动"。`testdata/v1app` 里就是这么写的，验收脚本会验证"点两次计数 → 改文案 → 重建 → 计数还是 2"。

### 什么时候能真的“秒改”

- **样式/文案走数据**（`theme.json` 等）：改文件 → 31 ms，状态不丢。这是最快的回路，适合反复调间距、配色、展示文案。
- **代码里硬编码的字面量**：没有捷径，只能重编译。Go 是静态编译，没有 Flutter 那种运行时代码替换。

## 逐页巡检与截图

`-shots` + `-pages` 依次按标签点击、每页落一张 PNG，用来回答"所有页面都渲染得出来吗"：

```bash
./mygo-preview.exe -open=false \
  -shots ./shots/gallery \
  -pages "Button,Theme,Paragraph,...,DiffView" \
  ../mygo-antdesign
```

```
  walking 100 pages into shots/gallery
    Button                         87170 B  ok        001-Button.png
    ...
    DiffView                       73981 B  ok        100-DiffView.png
  walked 100 pages
```

标签不是坐标：宿主在渲染树里按文字找元素，找不到就把可滚动列表**回顶部逐行下扫**（长侧栏只渲染视口内的行，坐标法必然失效）。`Find` 只返回第一个同名标签、且可能是被裁掉的空矩形，所以点击走 `Tester.Click(label)`（它会挑可达实例）。

想拿页面清单：在能 import `samples` 的地方打印 `samples.Pages()` 的 `Name`，逗号拼起来即可。

---

## 生成物、清理与多实例

全部生成物在 **`<项目>/.mygopreview/`**（点开头 → `go build ./...`、`go vet ./...` 都看不到）：

```
.mygopreview/
  preview.mod  preview.sum   你的 go.mod 副本 + 宿主 require/replace
  hostlib/                   带正确驱动的宿主拷贝（独立 module）
  app/                       entry.go + 改写后的 main.go（overlay 的实体文件）
  overlay.json               go build -overlay 的载荷
  session.json               运行中宿主的 URL / 尺寸 / pid
  preview.exe                构建产物
```

- **要不要 gitignore**：建议加一行 `.mygopreview/`（本项目自己的 `.gitignore` 已含）。
- **能不能删**：随便删，下次启动自动重建（约 3–4 s）。
- **会不会污染你的项目**：不会。`go.mod` 没动（用 `-modfile`），源码没动（用 `-overlay`）。唯一写入项目目录的是 `.mygopreview/`。
- **多实例**：不同项目用不同端口即可；同一个项目起第二个实例会撞端口，用 `-addr 127.0.0.1:0` 让系统分配。
- **`session.json`**：宿主启动时写、工具读它拿真实地址；IDE 插件/脚本也读它，不用猜端口：

```json
{ "url": "http://127.0.0.1:5180/", "addr": "127.0.0.1:5180",
  "title": "mygo-antdesign Gallery dev", "width": 1280, "height": 800,
  "pid": 19996, "manager": 29240, "started": "2026-12-12T17:54:26+08:00" }
```

`pid` 是宿主（`preview.exe`），`manager` 是拉起它的 `mygo-preview` 进程——**要停就停 manager**：只杀宿主会让工具立刻重建重启，等于没停。

---

## 排错

| 症状 | 原因 | 做法 |
|---|---|---|
| `127.0.0.1 拒绝连接` / `ERR_CONNECTION_REFUSED` | 预览进程已退出（关窗、Ctrl+C、被杀） | 重跑命令；地址只在运行期间有效 |
| `listen ... address already in use` | 端口被占（常见：上一个实例没退干净） | 换端口，或 `-addr 127.0.0.1:0` |
| `找不到可预览的包` / `no view found` | 视图不在导出函数里，或签名不是"无参 / 单个 `*ui.Context`" | `-pkg` + `-view` 指定；或给视图加导出包装 |
| `视图是 (*T).View 但找不到 NewT()` | 方法视图缺构造函数 | 加 `func NewT() *T`，或把类型导出后靠 `&T{}` |
| 页面能开但一片黑 | 首帧还没到（宿主刚重启）或编译失败 | 看顶部横幅与 `/api/stats` 的 `buildErr`；稍等一帧 |
| 点了没反应 | 控件本身没实现？先用 `/api/click?text=…` 确认标签能点到 | 若 `/api/click` 也不动，说明该控件不响应点击 |
| 中文变方框 | 缺字体 | 系统装中文字体，或项目里 `ui.RegisterFont` |
| 找不到 `github.com/egoist/mygo` | 模块缓存没有、网络又不可达 | 先在项目里 `go mod download github.com/egoist/mygo` |
| 预览比真机糊 / 太小 | 默认 1× 且等比缩放 | 点 `2×`、或切 `1:1` |

调试用的三个开关：`-open=false`（不抢浏览器）、`curl /api/stats`（帧率与错误）、`curl /api/texts`（当前帧到底画了什么）。

---

## 原理

一句话：**把"开窗口"换成"在内存里画"，其余全是你的代码。**

```
cmd/mygo-preview            宿主编排
  project.go    AST 找包 / 找视图 / 找构造函数
  transform.go  main.go 改写：func main → func previewMain，摘掉 App.Run/os.Exit，剪失效 import
  app.go        overlay + modfile + 构建 + 换 exe + 监听文件
  vendor.go     vendor 宿主、嗅探 mygo 世代、接线 modfile
hostlib/                    预览宿主（被 vendor 进项目）
  host.go       HTTP、帧管道、输入分发、脏帧判定
  driver.go     mygo v1.x 驱动  ┐ 只保留匹配的一个
  driver_v0.go  mygo v0.x 驱动  ┘
  page.go       浏览器 UI（canvas + 指针/滚轮/键盘 + 工具栏）
```

三个关键决定：

1. **不复制源码**。`package main` 不能被 import，而预览必须跑它的 `View`。这里用 `go build -overlay`：把 `<pkg>/main.go` 映射成改写副本、往同一个包里"凭空添加"入口文件。包还是那个包，`internal/` 能导、build tag 生效、磁盘零改动。
2. **不动 `go.mod`**。宿主依赖走 `-modfile=.mygopreview/preview.mod`（你的 go.mod 副本 + 两行 replace），你自己的 `go mod tidy` 永远不会被它干扰。
3. **宿主与 mygo 版本解耦**。`Options.View` 是 `any`，差异被隔离进 driver；工具在 vendor 时按 `ui.NewTester` 的签名选驱动。宿主源码用 `go:embed` 编进工具，所以一个 exe 拷到任何机器都能用。

帧管道：`ui.Tester.Image()`（RGBA）→ 原始字节（`/frame.raw`，浏览器用）或 PNG（`/frame.png`，工具用）。浏览器 25 fps 轮询、空闲降到 8 fps；没有输入且没有待处理帧时直接 `204`，不耗 CPU。**任何输入都会把帧标脏**——hover 的重绘发生在事件处理内部，只看"有没有待处理帧"会漏掉它。

---

## 局限

- **逻辑改动要重编**。3.5 s 是 Gallery 体量（100 个示例包 + 巨大的 `ant` 包 + 28 MB 链接）的实测；小项目快得多，但到不了毫秒。
- **状态不跨重编**。样式层重建保状态；代码层重启进程，状态归零。
- **预览不了系统集成**：原生菜单、系统对话框、WebView、真实 GPU 材质（`ui.Tester` 里是空实现）。
- **字体度量与真机同源但平台有别**：DPI、字体回退可能带来细微差异。
- **`-mode design`（完全不编译、解释源码）只覆盖声明式子集**：遇到组件库、信号、闭包就停。Gallery 这类项目必须走编译路径。

---

## 为什么不走解释器引擎（已实测，别再重跑）

“只解释 view、让 ui/ant 保持编译态”是唯一可能把改代码压到 100 ms 的路线。已经验证到能跑通的程度：

- 5 行的 view：装载 + 渲染 **86–157 ms**，出图与编译版**逐字节相同**；
- 12 个第三方包的原生绑定（`qexp`）能自动生成，共 3 054 行、约 4 分钟；
- **但真实 `gallery` 的 View 装载 7.0 s 后失败**：`undefined: ui.Local`。

原因是 `ui.Local[T]` 这类泛型函数**无法从原生包导出**（`qexp` 会 `skip typeparam`），而 app 的视图代码里有 **296 处** `ui.Local(`。连“把 ui 也解释掉”的兜底也不行：32 s 后撞上 ixgo 内部 SSA 错误。

结论：**机制成立，但规模不成立**。单态化 shim 生成器已写出来并跑通（308 处泛型 → 20 个包装函数 + 2 个别名），真实示例页 `button.Basic` 的解释版出图与编译版**逐字节相同**；但装载成本随包数线性增长（1 包 2.0 s、12 包 6.6 s、顶层包 6.9 s），而且**同进程重复装载不加速**——每次都要重新 typecheck 整棵 import 树。也就是说重载≈7 s，还不如现在 5 秒的编译。所以这条路不再推进。完整数据、边界（本地类型参数无法 shim）与设计留档在 [`docs/ixgo-engine.md`](docs/ixgo-engine.md)，工具在 [`scripts/ixgo-spike/`](scripts/ixgo-spike/)。

同理，wasm 路线也已排除：Go→wasm 的增量链接 3.7 s（与原生同价），运行时还要为 30 MB 模块重做 JIT（wazero 实测 18.1 s）。

## 静态线框模式：`mygo-frame`（不编译项目，直接出 HTML）

```
go run ./cmd/mygo-frame -project ../mygo-antdesign -title "mygo-antdesign Gallery"
go run ./cmd/mygo-frame -project ../mygo-antdesign -serve 127.0.0.1:7780
```

`mygo-frame` 用 `go/types` **分析**（不编译）目标项目，找出每个 `func(*ui.Context)` 的调用树，翻译成 HTML：

- **任何 mygo 项目都能用**：翻译对象是 mygo 原生 ui 的元素 API（Element 的 356 个样式方法 ≈ CSS 属性面）与组件库扩展包（ant 内置）；
- **快**：不编译、不链接——装载 5.1 s、分析 <1 s、全站输出 0.7 s（367 个视图函数、1 430 次可视组件调用）；
- **覆盖 100%**：每个调用都有一个明确归属——组件 1430 全部渲染（专用映射 + 签名驱动），非视觉调用 318 明确跳过；样式方法 2455 全部决策（CSS 1131 + 非视觉忽略 1324）。条件分支以 `if g.dark` 标签呈现，动态文本显示 `«表达式»`；
- 布局用 CSS flex 对应 `Row/Column`，间距/颜色/圆角来自主题公式的移植（`Space(n)=n*4`、`ControlHeight=Space(8)`…）。

这是**评审级**的线框（结构/文案/组件类型正确，字体度量有细微差），不是像素级预览；像素级仍走上面的编译预览。实现与判据见 `docs/ixgo-engine.md`。

## 路线图：做成 IDE 插件

这个工具的形状天生适合被 IDE 托管：**它是一个常驻的 HTTP 服务 + 一组 JSON 接口**，插件只需要"起进程、拿到地址、塞进 webview"。不是模拟器，也不依赖 IDE 的渲染能力。

已经为此打好的地基：

| 能力 | 现状 |
|---|---|
| 端口不确定也能用 | `-addr 127.0.0.1:0` + 启动后写 `session.json`（url/尺寸/pid） |
| 机器可解析的启动行 | `mygo preview on http://127.0.0.1:PORT/ (view 1280x800 DIP)` |
| 不抢浏览器 | `-open=false` |
| 状态查询 | `/api/stats`（`buildErr`、`frame`、`reloads`） |
| 程序化操作 | `/api/click`、`/api/texts`、`/api/input` |
| 静态截图 | `/frame.png`（可直接当 webview 的 img src 或缩略图） |
| 进程生命周期 | 工具被杀会带走宿主（stdin 管道看门狗），不会留孤儿占端口 |

要做的三件事（详见 [`docs/ide-integration.md`](docs/ide-integration.md)）：

1. **结构化事件流**：`-json` 输出 NDJSON（`ready` / `building` / `built` / `build-error` / `reloading`），插件不用轮询日志。
2. **文件 → 视图映射**：`mygo-preview -list` 列出包内所有视图；插件据此实现"当前文件对应的预览"和下拉切换。
3. **保存即刷新**：插件在 `onDidSaveTextDocument` 时无需额外动作（工具已在监听），但要区分"重建中"状态，避免 webview 闪白。

---

## 测试与验收

```bash
go test ./...                     # AST 改写的行为测试（含真实 app 的 main.go 形状）
go vet ./...

bash scripts/verify-compat.sh     # 两代 mygo：起服务 → 取帧 → 点侧栏 → 点按钮 → 查编译错误
bash scripts/verify-interact.sh   # 交互：一次点击只加一次、hover 必须重绘、空闲不刷帧、滚轮真的滚

node scripts/verify-browser.mjs              # 真浏览器（无头 Edge + CDP），默认预览 ../mygo-antdesign
node scripts/verify-browser.mjs --fresh      # 重启预览而不是复用
node scripts/verify-browser.mjs --url http://127.0.0.1:5180/   # 用已有实例
node scripts/verify-browser.mjs --project ./testdata/v1app     # 换项目
     # 断言：hover 变色 / 点击导航 / 滚轮滚动 / "展开代码"只切一次 / 搜索框输入过滤侧栏

go run ./scripts/pixdiff a.png b.png   # 两帧差了多少像素、差在哪
```

三个脚本共用 `scripts/lib.sh`（构建工具、按 `session.json` 找端点、复用/停止实例），并都**优先复用已经在跑的预览**：你在浏览器里开着的那个不会被抢走；需要干净状态时传 `--fresh` 或让脚本自己停。

`testdata/*` 是三套独立 module 的验收样例（`v0app` / `v1app` / `v1func`），本仓库的 `go build ./...` 不会碰它们。`hostlib/driver_v0.go` 带 `//go:build mygo_v0`，由 vendored 拷贝在 v0 项目里编译——`testdata/v0app` 与 Gallery 都是它的验收现场。

---

## 仓库结构

```
cmd/mygo-preview/     预览工具（编排层）
  project.go          找包、找视图、找构造函数（AST，不靠正则）
  transform.go        main.go 改写（main → previewMain）
  app.go              overlay + modfile + 构建/换 exe/监听循环
  vendor.go           宿主 vendor、mygo 世代嗅探、modfile 接线
  walk.go             -shots/-pages 逐页巡检
  design.go           -mode design：解释源码的预览（实验）
hostlib/              可嵌入的预览宿主
  host.go             HTTP、帧管道、输入分发、脏帧判定、会话文件
  driver.go           mygo v1.x 驱动
  driver_v0.go        mygo v0.x 驱动（vendored 时改名为 driver.go）
  page.go             浏览器 UI（canvas + 输入 + 工具栏）
  parent.go           父进程看门狗（工具死了宿主跟着退）
  source.go           go:embed 自身源码，供工具就地 vendor
design/               源码解释器（-mode design，实验性）
testdata/             三套验收样例（独立 module）
scripts/              兼容性 / 交互 / 真浏览器验收 + pixdiff
docs/                 原理与 IDE 集成设计、早期性能分析
assets/gallery/       预览截图
```

## License

MIT
