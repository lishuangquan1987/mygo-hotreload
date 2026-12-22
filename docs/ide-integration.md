# 在 IDE 里预览：集成设计

目标：在 VSCode / JetBrains / Zed / Neovim 里，对任意 mygo 原生 UI 项目**一键预览**，保存即更新，不用开窗口、不用打包。

结论先说：**预览器已经是"常驻服务 + JSON 接口"的形状，IDE 插件只是一层壳**——起进程、读地址、塞 webview。不需要为 IDE 改渲染管线。

---

## 1. 为什么这个形状适合 IDE

```
┌──────────────┐   spawn/-open=false   ┌────────────────────┐
│  IDE 插件    │ ────────────────────► │ mygo-preview.exe   │
│              │ ◄──── session.json ── │  ├ 构建 app 包      │
│  Webview     │      (url/pid)        │  └ preview.exe ────┼─► ui.Tester 光栅化
│  iframe ─────┼──── HTTP 127.0.0.1 ──►│      :port         │    → RGBA/PNG
└──────────────┘                       └────────────────────┘
```

- 渲染全在 Go 进程里（CPU 光栅化），**插件不需要 GPU、不需要编译前端资源**。
- 交互走 HTTP（`/api/input`）或直接由页面内的 JS 发（iframe 同源限制只影响读，不影响发）。
- 插件只管三件事：**进程生命周期、地址发现、状态展示**。

---

## 2. 三种集成形态

| 形态 | 做法 | 优点 | 代价 |
|---|---|---|---|
| **A. 编辑器内嵌 webview**（推荐） | WebviewPanel 里放 `<iframe src="http://127.0.0.1:PORT/">` | 与代码并排、快捷键直连、像内置预览 | 需要 CSP 放行 `frame-src` |
| **B. 外部浏览器** | 插件起进程 + `env.openExternal(url)` | 零兼容风险，多显示器友好 | 不在编辑器里，焦点来回切 |
| **C. 侧栏缩略图** | 只取 `/frame.png`（1–2 fps）当预览图 | 省电、适合"扫一眼" | 不可交互 |

建议 M1 先做 A（失败时自动退回 B），C 作为可选低功耗模式。

---

## 3. 进程与端口契约

这些是**已经实现并会在后续版本保持**的约定，插件可以直接依赖：

| 约定 | 说明 |
|---|---|
| `-addr 127.0.0.1:0` | 让系统分配端口，避免多项目/多实例冲突 |
| `<项目>/.mygopreview/session.json` | 宿主启动后写入，内容见下；工具读它拿真实地址 |
| 启动日志行 `mygo preview on http://HOST:PORT/ (view WxH DIP)` | 固定形状，供解析；推荐优先用 `session.json` |
| `-open=false` | 不抢浏览器焦点 |
| `-json`（**待实现**） | NDJSON 事件流，见 §7 |
| 进程退出 | 工具被杀时宿主跟着退（stdin 管道看门狗），不留孤儿占端口 |
| 只写 `.mygopreview/` | 插件可以把整个目录当缓存，随项目一起删除 |

`session.json`：

```json
{
  "url": "http://127.0.0.1:5180/",
  "addr": "127.0.0.1:5180",
  "title": "mygo-antdesign Gallery dev",
  "width": 1280,
  "height": 800,
  "pid": 28736,
  "started": "2026-12-12T17:19:29+08:00"
}
```

插件判断"还活着"的方式：`fetch(url + "api/stats")` 成功即可；`pid` 仅作辅助（跨平台判活不可靠）。

---

## 4. VSCode 扩展骨架

```
mygo-preview-vscode/
├─ package.json
├─ src/extension.ts
└─ media/            （无需构建前端：预览页由 Go 服务提供）
```

`package.json`（贡献点）：

```jsonc
{
  "name": "mygo-preview",
  "displayName": "mygo 原生 UI 预览",
  "activationEvents": ["workspaceContains:**/mygo.json", "workspaceContains:go.mod"],
  "main": "./out/extension.js",
  "contributes": {
    "commands": [
      { "command": "mygoPreview.start", "title": "mygo: 启动预览" },
      { "command": "mygoPreview.stop", "title": "mygo: 停止预览" },
      { "command": "mygoPreview.reload", "title": "mygo: 重建视图树" },
      { "command": "mygoPreview.openExternal", "title": "mygo: 在浏览器中打开" }
    ],
    "configuration": {
      "title": "mygo preview",
      "properties": {
        "mygoPreview.executable": { "type": "string", "default": "mygo-preview", "description": "mygo-preview 可执行文件路径" },
        "mygoPreview.pkg": { "type": "string", "default": "", "description": "要预览的包目录，留空自动探测" },
        "mygoPreview.view": { "type": "string", "default": "", "description": "视图名，留空自动探测" },
        "mygoPreview.addr": { "type": "string", "default": "127.0.0.1:0", "description": "监听地址，:0 表示由系统分配" },
        "mygoPreview.openIn": { "type": "string", "enum": ["webview", "external", "both"], "default": "webview" }
      }
    }
  }
}
```

`src/extension.ts`（核心逻辑，去掉异常处理约 120 行）：

```ts
import * as vscode from 'vscode';
import { spawn, ChildProcess } from 'child_process';
import * as fs from 'fs';
import * as path from 'path';

let proc: ChildProcess | undefined;
let panel: vscode.WebviewPanel | undefined;

function sessionPath(root: string) {
  return path.join(root, '.mygopreview', 'session.json');
}

async function waitSession(file: string, timeoutMs = 30000): Promise<string> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const s = JSON.parse(fs.readFileSync(file, 'utf8'));
      if (s.url) return s.url;
    } catch { /* 还没写 */ }
    await new Promise(r => setTimeout(r, 150));
  }
  throw new Error('预览没有在 30s 内就绪');
}

export async function start(ctx: vscode.ExtensionContext) {
  const root = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath;
  if (!root) throw new Error('请先打开一个工作区');

  const cfg = vscode.workspace.getConfiguration('mygoPreview');
  const exe = cfg.get<string>('executable') || 'mygo-preview';
  const args = ['-open=false', '-addr', cfg.get<string>('addr') || '127.0.0.1:0'];
  if (cfg.get('pkg')) args.push('-pkg', cfg.get('pkg')!);
  if (cfg.get('view')) args.push('-view', cfg.get('view')!);
  args.push(root);

  fs.rmSync(sessionPath(root), { force: true });        // 清掉上次的会话
  proc = spawn(exe, args, { cwd: root, stdio: ['pipe', 'pipe', 'pipe'] });

  const out = vscode.window.createOutputChannel('mygo preview');
  proc.stdout!.on('data', d => out.append(d.toString()));
  proc.stderr!.on('data', d => out.append(d.toString()));

  const url = await waitSession(sessionPath(root));
  const mode = cfg.get<string>('openIn');

  if (mode === 'external') {
    await vscode.env.openExternal(vscode.Uri.parse(url));
    return;
  }
  showWebview(url, ctx);
  if (mode === 'both') await vscode.env.openExternal(vscode.Uri.parse(url));
}

function showWebview(url: string, ctx: vscode.ExtensionContext) {
  if (panel) { panel.reveal(); panel.webview.html = html(url); return; }
  panel = vscode.window.createWebviewPanel('mygoPreview', 'mygo 预览',
    { viewColumn: vscode.ViewColumn.Beside, preserveFocus: true },
    { enableScripts: true, retainContextWhenHidden: true });
  panel.webview.html = html(url);
  panel.onDidDispose(() => { panel = undefined; }, null, ctx.subscriptions);
}

// CSP 只放行 127.0.0.1 的 iframe：预览页自带脚本，不需要额外 source。
function html(url: string) {
  return `<!doctype html><html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy"
      content="default-src 'none'; frame-src ${url} http://127.0.0.1:*; style-src 'unsafe-inline';">
<style>html,body,iframe{margin:0;padding:0;width:100%;height:100%;border:0;background:#0f0f12}</style>
</head><body><iframe src="${url}" allow="clipboard-read; clipboard-write"></iframe></body></html>`;
}

export function stop() {
  proc?.kill();          // 工具会带走宿主（stdin 看门狗）
  proc = undefined;
  panel?.dispose();
  panel = undefined;
}
```

`activate()` 里注册三件事：

```ts
export function activate(ctx: vscode.ExtensionContext) {
  ctx.subscriptions.push(
    vscode.commands.registerCommand('mygoPreview.start', () => start(ctx)),
    vscode.commands.registerCommand('mygoPreview.stop', stop),
    vscode.commands.registerCommand('mygoPreview.reload', () =>
      fetch(sessionUrl() + 'api/reload', { method: 'POST' })),
    vscode.commands.registerCommand('mygoPreview.openExternal', () =>
      vscode.env.openExternal(vscode.Uri.parse(sessionUrl()))),
  );
  ctx.subscriptions.push({ dispose: stop });
}

function sessionUrl(): string {
  const root = vscode.workspace.workspaceFolders![0].uri.fsPath;
  return JSON.parse(fs.readFileSync(sessionPath(root), 'utf8')).url;
}
```

**保存即更新**已经免费：工具在监听 `.go` 文件，重建完会继续在同一端口服务，webview 不需要刷新。

---

## 5. 状态与错误展示

| 事件 | 插件怎么做 |
|---|---|
| 启动中 | 面板显示"正在构建…"占位（`/api/stats` 的 `frame` 为 0 说明还没出帧） |
| 已就绪 | 直接把 URL 塞 iframe |
| 编译失败 | 轮询 `/api/stats` 的 `buildErr`（1s 一次），有值就在面板底部显示徽标 —— **旧版本仍在服务，不要销毁 iframe** |
| 宿主崩溃 | `proc.on('exit')` → 提示"预览已停止"，提供"重启"按钮 |

不要在每次保存时重建 webview：`iframe` 一旦重建，滚动位置和状态都会丢。

---

## 6. 文件 → 视图映射（M2）

Gallery 这类项目一个包里有 100 个页面。插件想要"当前文件对应的预览"，需要工具提供清单：

```bash
mygo-preview -list ./gallery            # 待实现
# {"views":[{"name":"(*Gallery).View","file":"app.go","group":"gallery"}]}
```

拿到清单后：

- 状态栏放一个下拉（`AppView / SettingsView / …`），切换时重启工具（或后续用 `/api/view?name=` 在进程内切换）；
- 侧栏/编辑器标题按钮"预览此视图"；
- 更进一步：把页面锚点编码进 URL（`?page=Table`），让 IDE 的"转到定义"能定位到某个控件页——这一条依赖 gallery 自己的 hash 路由，不适合通用方案。

---

## 7. 需要工具侧补的三件事

按优先级：

| # | 需求 | 形态 | 工作量 |
|---|---|---|---|
| 1 | **结构化事件流** | `-json` → NDJSON：`{"ev":"building"}` / `{"ev":"built","ms":3720}` / `{"ev":"build-error","err":"…"}` / `{"ev":"ready","url":"…"}` | 小（在 `app.go` 的监督循环里打点） |
| 2 | **视图清单** | `-list` → 输出 JSON 后退出（复用 `project.go` 的 AST 分析） | 小 |
| 3 | **进程内切视图** | `POST /api/view {"name":"SettingsView"}`（宿主需要重建 tester 并换 View 函数指针） | 中 |

有了 1、2，插件就能做到"零轮询、零日志解析"；3 是体验优化（切视图不用重启进程）。

---

## 8. 其他 IDE

同一套进程/端口契约，只是外壳不同：

| IDE | 做法 | 备注 |
|---|---|---|
| **JetBrains**（GoLand / IDEA） | `JBCefBrowser` 加载 `url`，ToolWindow 里停靠 | 与 VSCode 版本共用 exe 与参数 |
| **Zed** | 内置 web 面板（`webview`）指向 `url`；或 `open` 外部浏览器 | 扩展 API 较新，先做外部浏览器 |
| **Neovim** | 起进程 + `vim.ui.open(url)`；或 `snacks.nvim` 的 image 浮动窗显示 `/frame.png` | 键盘流用户的"扫一眼"方案 |
| **Emacs** | `xwidget-webkit` 指向 `url` | 同上 |
| **CI / 无人值守** | 不用 IDE：`-shots` 巡检 + `pixdiff` 基线比对 | 已可用 |

多项目对插件意味着：一个工作区里多个 mygo 项目可以各自内嵌，也可以用 `/api/workspace` 在面板顶部做一个项目选择器（预览页已经这么做了）。扩展只需要把 `session.json` 与 `/api/workspace` 当作数据源，不必实现自己的进程拓扑。

---

## 9. 为什么不做成 LSP

预览不是语言服务：LSP 的 `textDocument/*` 通知对"持续渲染 + 像素流"没有帮助，而 LSP 客户端也不适合承载 iframe。

但两者可以**共享进程管理**：未来若做 `mygo-lsp`（跳转、补全、诊断），插件可以让 LSP 与预览共用一个 `.mygopreview/` 工作目录，避免重复构建。当前不引入，是因为预览本身不需要语法层能力。

---

## 10. 里程碑

| 里程碑 | 交付 | 验收 |
|---|---|---|
| M0（已具备） | 工具本身：两代 mygo、交互、会话文件、HTTP 接口 | `scripts/verify-*.sh`、`verify-browser.mjs` 全绿 |
| M1（**已完成**） | VSCode 扩展：命令 + webview 分栏 + 编译错误徽标 + 工具随包分发 | Gallery 项目里保存 `app.go`，秒级面板更新；写错语法红标且旧画面不消失 |
| M2（**已完成**） | `-list` 视图清单 + 光标→视图切换（`-at`/`/api/view`）+ 导航记忆 | 插件打开 view 文件自动跟随；重建后回到原视图（`verify-nav.py`） |
| M3 | 截图基线（`-shots` 接进插件）+ 多项目并行 | 一个工作区多个 mygo 项目各自独立端口 |
| M4 | 远程/容器：`-addr 0.0.0.0:PORT` + token 校验（**需要新做鉴权**，当前无鉴权，仅限本机） | 远程开发场景可用 |

> 安全提醒：预览服务**没有鉴权**，只应监听回环地址。若要做远程预览，必须先在 `/` 与 `/api/*` 上加 token 校验，否则等于把"能点你应用界面"的接口暴露给网络。

---

## 11. 扩展时代的接口增量（v0.3+）

编辑器扩展（VSCode/Zed）在原有契约之上新增以下只增不改的接口：

| 接口 | 方法 | 说明 |
|---|---|---|
| `/api/view` | POST | `{"name":"<key>"}` 切换到注册视图（进程内，毫秒级，fit-to-content）；`{"name":"__app__"}` 返回应用主视图并恢复应用尺寸 |
| `/api/click` | POST | `{"text":"<label>"}` 点击标签中央（应用自身侧栏导航与测试通道）；导航日志会记住该标签 |
| `/api/navlog` | GET/POST | GET 取导航日志；POST `{"labels":[…]}` 在新宿主上重放 |
| `/api/stats` 新字段 | — | `view`（当前命名视图，""=整应用）、`appW/appH`（应用真实请求尺寸，聚焦模式下页面用它显示"应用默认"） |
| `-at FILE -line N` | CLI | 编辑器键位直连：解析光标所在视图并切换，不编译 |
| `-list` | CLI | 输出全部可预览视图 JSON（name/pkg/file/line/kind/isMain/recv，另有 key=当前目录预览实际注册的 /api/view 键；不可切换的视图无 key），插件做"文件→视图"映射 |
| `Options.Views` | hostlib | 入口生成器注册的命名视图表（同模块全部包的函数视图 + 本包方法视图） |
| `Options.NavFile` | hostlib | 导航记忆文件：`{"labels":[…],"view":"…"}`，消费一次（同 StateFile 语义） |
| `/api/values` | POST | 设计值热更新：`{"epoch":<int64>,"values":[{"k":<key>,"kind":"string\|int\|uint\|float\|bool",…}]}`，`epoch` 不大于已应用值时返回 `{"ok":true,"stale":true}`；成功 `{"ok":true,"epoch":…,"count":N,"reloadMs":…}` |
| `/api/events` | GET (SSE) | 宿主推送 `event: frame` / `event: wake`（重载、视图切换、主题/错误变化时）；页面据此立刻拉 `/frame.raw?since=`，不再等空闲轮询。`EventSource` 不可用时页面自动退回轮询 |
| `/api/buffer` | POST | 扩展把未保存的 Go 缓冲 `{"file":"绝对路径","text":"全文"}` 交给工具后台预编译（经宿主转发到工具控制口）；预览宿主本身不编译 |
| 工具控制口 `/buffer` | POST | 同上（由宿主 `/api/buffer` 转发）；schema 同上一行 |
| `-hotvalues=false` | CLI | 关闭设计值字面量改写与对应热更新（对照/排查） |

### nav.json 的恢复顺序

1. `/api/click`（POST JSON `{"text":"…"}`）或页面真实点击记录 `labels`；带 `SaveState+LoadState` 的应用在重建后先恢复完整状态，恢复成功时不再重放点击（避免有副作用的点击执行两次），真实点击也不会记入标签日志
2. `view` 非空：精确恢复命名视图（编辑器光标语义）
3. 否则 `labels` 非空且未恢复状态：按序重放标签点击（应用自身导航语义）
4. 都没有：冷启动主页（原有行为）

### 二进制随扩展分发

`vscode-ext/bin/mygo-preview-<GOOS>_<GOARCH>.exe` 由扩展激活时装到
`%LOCALAPPDATA%/mygo-preview/bin/mygo-preview-<ext-version>.exe`。版本化
文件名让旧预览在新工具安装时继续跑（Windows 文件锁），`.gitignore` 只排除
vsix 产物，二进制本体进仓库（离线分发的前提）。

---

## 12. 对工具改动时的兼容性承诺

给插件作者（也就是未来的我们）：

- `session.json` 字段**只增不减**；`url` 永远可用。
- `/api/stats` 的 `w/h/scale/frame/buildErr/reloads/view/appW/appH` 保持语义；新增字段允许。
- `/api/input` 的 `kind` 只增不改。
- `/api/view` 的 `__app__` 保留名与注册键语义（裸函数名 / `Recv.Name` / `Dir.Func`）不变。
- `-addr :0`、`-open=false`、`-shots/-pages`、`-pkg/-view`、`-list`、`-at/-line` 不做破坏性变更。
- 破坏性改动请同时升 `session.json` 的 `protocol` 字段（**待加**），插件据此降级。
