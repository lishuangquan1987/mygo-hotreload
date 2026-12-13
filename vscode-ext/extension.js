// mygo-preview VSCode extension.
//
// The preview itself is the mygo-preview tool: it renders the real UI through
// ui.Tester and serves it on 127.0.0.1. This extension is the shell around it:
//
//   * start/stop the tool as a child process (like a terminal would)
//   * host the preview page in a webview panel, docked next to the editor
//   * "preview view under cursor": run the tool's -at command, which resolves
//     the enclosing view function and switches the running preview to it
//     in-process (~10ms, no recompile)
//   * show the compile status in the status bar (building / error / ok) by
//     polling /api/stats — the page keeps serving the last good build
//
// No bundler, no runtime dependencies: plain CommonJS, so a `vsce package`
// produces a .vsix that installs offline.

const vscode = require('vscode');
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');
const http = require('http');

// The view detection is shared between the CodeLens provider and the -at
// command: a Go function is a view candidate when it is exported, has zero
// or one parameters, and (for zero-arg) returns nothing. Recursion-free
// regex scanning is deliberately crude but instant; the tool's -at does the
// precise AST resolution when clicked.
const FUNC_RE = /^\s*func(?:\s+\([^)]*\)\s*)?\s*([A-Z]\w*)\s*\(/;

let proc = undefined;      // the running mygo-preview tool
let panel = undefined;     // the webview panel
let statusItem = undefined;
let pollTimer = undefined;
let followTimer = undefined;
let lastBuildErr = '';
let out = undefined;

// toolHome is where the extension installs the bundled mygo-preview binary:
// a machine-global location, so the tool is available to every workspace and
// survives extension updates. The binary ships inside the .vsix — nothing to
// build, nothing to configure after installing.
function toolHome() {
  return path.join(process.env.LOCALAPPDATA ?? process.env.HOME ?? '.', 'mygo-preview', 'bin');
}

// goPlatform maps Node's platform/arch to the Go GOOS_GOARCH pair the bundled
// binary is named after (mygo-preview-windows_amd64.exe …).
function goPlatform() {
  const os = { win32: 'windows', darwin: 'darwin', linux: 'linux' }[process.platform] ?? process.platform;
  const arch = { x64: 'amd64', arm64: 'arm64' }[process.arch] ?? process.arch;
  return `${os}_${arch}`;
}

function exeSuffix() {
  return process.platform === 'win32' ? '.exe' : '';
}

// installTool copies the binary bundled in this extension into toolHome,
// named with the extension version: a running preview.exe from a previous
// version would lock a shared filename on Windows, and versioned names let
// the old preview keep serving while the new one takes over.
function installTool() {
  const ext = vscode.extensions.getExtension('mygo.mygo-preview');
  const version = ext ? ext.packageJSON.version : '0.0.0';
  const src = path.join(__dirname, 'bin', `mygo-preview-${goPlatform()}${exeSuffix()}`);
  if (!fs.existsSync(src)) {
    throw new Error(`the extension package is missing its bundled tool (${src}); reinstall the extension`);
  }
  const dir = toolHome();
  fs.mkdirSync(dir, { recursive: true });
  const dst = path.join(dir, `mygo-preview-${version}${exeSuffix()}`);
  if (!fs.existsSync(dst) || fs.statSync(dst).size !== fs.statSync(src).size) {
    fs.copyFileSync(src, dst + '.tmp');
    fs.renameSync(dst + '.tmp', dst); // same volume: atomic
    log(`installed tool ${path.basename(dst)}`);
  }
  return dst;
}

function toolPath() {
  // Explicit setting wins; otherwise the globally installed binary.
  const raw = vscode.workspace.getConfiguration('mygoPreview').get('toolPath', '');
  if (raw) {
    return raw.replace(/\$\{workspaceFolder\}/g, (vscode.workspace.workspaceFolders?.[0]?.uri.fsPath ?? '.'));
  }
  const ext = vscode.extensions.getExtension('mygo.mygo-preview');
  const version = ext ? ext.packageJSON.version : '0.0.0';
  return path.join(toolHome(), `mygo-preview-${version}${exeSuffix()}`);
}

function addr() {
  return vscode.workspace.getConfiguration('mygoPreview').get('addr', '127.0.0.1:5180');
}

function baseUrl() {
  return 'http://' + addr();
}

function log(line) {
  if (!out) {
    out = vscode.window.createOutputChannel('mygo preview');
  }
  out.appendLine(line);
}

// sessionPath is where the tool publishes the real URL (the OS may pick the
// port when -addr asks for :0).
function sessionPath() {
  const root = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath;
  return root ? path.join(root, '.mygopreview', 'session.json') : undefined;
}

function readSessionUrl() {
  const f = sessionPath();
  if (!f) return undefined;
  try {
    const s = JSON.parse(fs.readFileSync(f, 'utf8'));
    return s.url ? s.url.replace(/\/$/, '') : undefined;
  } catch {
    return undefined;
  }
}

function activate(context) {
  statusItem = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Right, 100);
  statusItem.command = 'mygoPreview.show';
  context.subscriptions.push(statusItem);

  context.subscriptions.push(
    vscode.commands.registerCommand('mygoPreview.start', () => startPreview()),
    vscode.commands.registerCommand('mygoPreview.stop', () => stopPreview()),
    vscode.commands.registerCommand('mygoPreview.show', () => showPanel()),
    vscode.commands.registerCommand('mygoPreview.previewCursorView', () => previewCursorView()),
    vscode.commands.registerCommand('mygoPreview.previewViewAt', (uri, line) => previewViewAt(uri, line)),
    vscode.languages.registerCodeLensProvider(
      { language: 'go', scheme: 'file' }, new MygoCodeLensProvider()),
  );
  startFollow();
}

// previewViewAt is the CodeLens entry point: the lens already knows the
// function's line, and clicking it starts the preview first if needed —
// the WPF-designer flow, one click from code to pixels.
async function previewViewAt(uri, line) {
  if (!proc || proc.killed) {
    await startPreview();
    if (!proc) return;
  }
  const file = uri.fsPath;
  const tool = installTool();
  const root = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath ?? path.dirname(file);
  const child = spawn(tool, ['-at', file, '-line', String(line)], { cwd: root });
  let text = '';
  child.stdout.on('data', (d) => { text += d; });
  child.stderr.on('data', (d) => { text += d; });
  child.on('exit', (code) => {
    text = text.trim();
    log(`-at ${path.basename(file)}:${line} → ${text || `exit ${code}`}`);
    if (code !== 0) {
      vscode.window.showWarningMessage(`mygo preview: ${text || 'that line is not inside a view function'}`);
      return;
    }
    const viewName = text.replace('previewing ', '');
    statusItem.text = `$(eye) ${viewName}`;
    if (panel) {
      panel.title = `mygo: ${viewName.split('/').pop()}`;
    }
    refreshPanelFrame();
    showPanel();
  });
}

function deactivate() {
  stopFollow();
  stopPolling();
  if (proc && !proc.killed) proc.kill();
}

// --- starting/stopping the tool -------------------------------------------

async function startPreview() {
  let tool;
  try {
    tool = installTool();
  } catch (e) {
    vscode.window.showErrorMessage(`mygo preview: ${e.message}`);
    return;
  }
  const root = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath;
  if (!root) { vscode.window.showErrorMessage('mygo preview: open a workspace first'); return; }
  if (proc && !proc.killed) {
    showPanel();
    return;
  }
  const args = ['-open=false', '-addr', addr(), root];
  log(`starting: ${tool} ${args.join(' ')}`);
  proc = spawn(tool, args, { cwd: root });
  proc.stdout.on('data', (d) => log(d.toString().trimEnd()));
  proc.stderr.on('data', (d) => log(d.toString().trimEnd()));
  proc.on('exit', (code) => {
    log(`preview exited (${code})`);
    proc = undefined;
    statusItem.text = '$(debug-stop) mygo: stopped';
  });
  // The tool publishes session.json once the host is up; the webview needs
  // the real URL (the OS may pick the port).
  const url = await waitSession(30);
  if (!url) {
    vscode.window.showErrorMessage('mygo preview: did not become ready in 30s (see the mygo preview output channel)');
    return;
  }
  startPolling();
  showPanel();
  vscode.window.showInformationMessage(`mygo preview running at ${url}`);
}

function stopPreview() {
  stopFollow();
  stopPolling();
  if (proc && !proc.killed) {
    proc.kill(); // the tool takes its host down with it (stdin watchdog)
  }
  proc = undefined;
  statusItem.text = '$(debug-stop) mygo: stopped';
}

async function waitSession(seconds) {
  const deadline = Date.now() + seconds * 1000;
  while (Date.now() < deadline) {
    const url = readSessionUrl();
    if (url) {
      try {
        await fetch(url + '/api/stats');
        return url;
      } catch { /* host not answering yet */ }
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  return undefined;
}

// --- CodeLens: a Preview button over every view function --------------------
//
// Like WPF/Avalonia designers, the button is *on the code* — no hotkey needed.
// The lens shows only when the file imports mygo's ui package, so ordinary Go
// files stay clean. Clicking runs the same -at switch as alt+p.

function importsMygoUI(text) {
  return /"github\.com\/egoist\/mygo\/ui"/.test(text);
}

// findViewFunctions lists the exported functions of a Go document that look
// like views, as {name, lineIndex}. Zero-arg functions must take no results
// (Run() error is a start-up function, not a view). The tool's -at command
// does the precise AST resolution when a lens is clicked; this scan only
// decides whether a lens is worth showing.
function findViewFunctions(text) {
  const out = [];
  const lines = text.split('\n');
  for (let i = 0; i < lines.length; i++) {
    const m = FUNC_RE.exec(lines[i]);
    if (!m) continue;
    const name = m[1];
    if (name === 'main') continue;
    const takesCtx = /\*\s*ui\.Context/.test(lines[i]);
    const zeroArgNoResult = /func\s+\w+\s*\(\s*\)\s*\{/.test(lines[i]);
    if (takesCtx || zeroArgNoResult) {
      out.push({ name, line: i });
    }
  }
  return out;
}

class MygoCodeLensProvider {
  provideCodeLenses(document) {
    if (document.languageId !== 'go' || !importsMygoUI(document.getText())) {
      return [];
    }
    const lenses = [];
    for (const v of findViewFunctions(document.getText())) {
      const range = new vscode.Range(v.line, 0, v.line, 0);
      lenses.push(new vscode.CodeLens(range, {
        title: '$(eye) Preview',
        command: 'mygoPreview.previewViewAt',
        arguments: [document.uri, v.line + 1],
      }));
    }
    return lenses;
  }
}

// --- the webview panel -----------------------------------------------------

function showPanel() {
  const url = readSessionUrl();
  if (!url) {
    vscode.window.showInformationMessage('mygo preview is not running. Start it first (alt+shift-p).');
    return;
  }
  if (panel) {
    panel.reveal(vscode.ViewColumn.Beside, true); // keep editor focus
    return;
  }
  panel = vscode.window.createWebviewPanel(
    'mygoPreview',
    'mygo preview',
    { viewColumn: vscode.ViewColumn.Beside, preserveFocus: true },
    { enableScripts: true, retainContextWhenHidden: true }
  );
  panel.webview.html = html(url);
  panel.onDidDispose(() => { panel = undefined; });
}

// The preview page is served by the tool itself (canvas + input plumbing);
// the webview frames it. The CSP must allow the local preview origin as a
// frame AND let that frame run its own scripts: a script-src 'none' here is
// inherited as a sandbox default by some webview builds and would leave the
// framed page's canvas poller dead — a black panel with a live host behind
// it (frame=0 forever). The frame is plain loopback HTTP, no mixed content.
function html(url) {
  return `<!doctype html>
<html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; frame-src ${url} http://127.0.0.1:*; style-src 'unsafe-inline'; img-src ${url} data:;">
<style>html,body{margin:0;height:100%;background:#14161d}
iframe{width:100%;height:100%;border:0;display:block}</style>
</head><body><iframe src="${url}" allow="pointer-lock"></iframe></body></html>`;
}

// --- view under the cursor --------------------------------------------------

// previewCursorView runs the tool's -at command for the active editor: the
// tool resolves the enclosing view function and switches the running preview
// to it in-process. Nothing is compiled, so this is cheap enough to mash.
// silent=true (auto-follow) keeps failures quiet: a cursor parked in a
// non-view function is normal, not an error worth a popup.
let atRunning = false;
let autoStartAttempted = false;
async function previewCursorView(silent) {
  const editor = vscode.window.activeTextEditor;
  if (!editor) return;
  if (!proc || proc.killed) {
    if (silent && !autoStartAttempted) {
      // Auto-follow starts the preview itself, exactly once per session:
      // that is the Flutter-previewer contract (open the project, the
      // preview is just there). If the first attempt failed, stay quiet
      // until the user acts deliberately.
      autoStartAttempted = true;
    }
    await startPreview();
    if (!proc) return;
  }
  if (atRunning) return; // collapse bursts: the latest schedule will re-run
  const file = editor.document.uri.fsPath;
  const line = editor.selection.active.line + 1;
  const tool = installTool();
  const root = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath ?? path.dirname(file);
  atRunning = true;
  const child = spawn(tool, ['-at', file, '-line', String(line)], { cwd: root });
  let outBuf = '';
  let errBuf = '';
  child.stdout.on('data', (d) => { outBuf += d; });
  child.stderr.on('data', (d) => { errBuf += d; });
  child.on('exit', (code) => {
    atRunning = false;
    const text = (outBuf + errBuf).trim();
    log(`-at ${path.basename(file)}:${line} → ${text || `exit ${code}`}`);
    if (code !== 0) {
      if (!silent) statusItem.text = '$(error) mygo: not a view here';
      return;
    }
    const viewName = text.replace('previewing ', '');
    statusItem.text = `$(eye) ${viewName}`;
    if (panel) {
      panel.title = `mygo: ${viewName.split('/').pop()}`;
    }
    refreshPanelFrame();
  });
}

// refreshPanelFrame opens the panel if it is not open yet. The framed page
// updates itself (the preview canvas polls for new frames), so an open panel
// must NOT be reloaded — reloading would lose scroll position and flash.
function refreshPanelFrame() {
  if (!panel) {
    showPanel();
  }
}

// Auto-follow (the Flutter-previewer behaviour): when enabled, the preview
// follows what the designer is looking at, without any button —
//   * the active editor changes onto a file with views → preview its view
//     at the cursor
//   * the document is saved → the tool hot-reloads anyway; the cursor
//     position is re-asserted so the view stays put
// Debounced: the -at command is ~50ms, but a switching cost exists on the
// host (tester rebuild), so bursts of cursor moves collapse into one.
let followPending = undefined;
function scheduleFollow(delayMs) {
  const conf = vscode.workspace.getConfiguration('mygoPreview');
  if (!conf.get('autoFollowCursor', false)) return;
  if (followPending) clearTimeout(followPending);
  followPending = setTimeout(() => {
    followPending = undefined;
    previewCursorView(true);
  }, delayMs ?? 400);
}

// startFollow wires the editor events once at activation. Whether follow
// actually fires is decided per-event by the setting, so toggling the setting
// needs no re-activation.
function startFollow() {
  if (followTimer) return;
  followTimer = true; // guards double-registration
  vscode.window.onDidChangeActiveTextEditor((editor) => {
    if (!editor || editor.document.languageId !== 'go') return;
    scheduleFollow(150); // fast: opening a file should feel instant
  });
  vscode.window.onDidChangeTextEditorSelection((e) => {
    if (!e.textEditor || e.textEditor.document.languageId !== 'go') return;
    scheduleFollow(700); // slow: cursor drifts over many views
  });
  vscode.workspace.onDidSaveTextDocument((doc) => {
    if (doc.languageId !== 'go') return;
    scheduleFollow(600); // after the tool settles (patch or recompile)
  });
  vscode.workspace.onDidChangeConfiguration((e) => {
    if (e.affectsConfiguration('mygoPreview')) {
      // Nothing to rewire: handlers check the setting live.
    }
  });
}
function stopFollow() {
  if (followTimer) { followTimer = undefined; }
  if (followPending) { clearTimeout(followPending); followPending = undefined; }
}

// --- status bar polling ------------------------------------------------------

function startPolling() {
  stopPolling();
  pollTimer = setInterval(pollOnce, 1000);
  pollOnce();
}

function stopPolling() {
  if (pollTimer) { clearInterval(pollTimer); pollTimer = undefined; }
}

async function pollOnce() {
  const url = readSessionUrl();
  if (!url) return;
  try {
    const res = await fetch(url + '/api/stats');
    const s = await res.json();
    if (s.buildErr) {
      if (s.buildErr !== lastBuildErr) {
        lastBuildErr = s.buildErr;
        log('build error:\n' + s.buildErr);
      }
      statusItem.text = '$(error) mygo: build error';
      statusItem.backgroundColor = new vscode.ThemeColor('statusBarItem.errorBackground');
    } else {
      lastBuildErr = '';
      statusItem.backgroundColor = undefined;
      statusItem.text = s.building ? '$(sync~spin) mygo: building…'
        : (s.view ? `$(eye) ${s.view}` : '$(eye) mygo: live');
    }
    statusItem.tooltip = new vscode.MarkdownString(
      `**${s.project ?? 'mygo'}** — view \`${s.view || '-'}\`  \n` +
      `frame ${s.frame} · reloads ${s.reloads} · ${Math.round(s.buildMs)}ms build`);
    statusItem.show();
  } catch {
    statusItem.text = '$(plug) mygo: offline';
  }
}

module.exports = { activate, deactivate };
