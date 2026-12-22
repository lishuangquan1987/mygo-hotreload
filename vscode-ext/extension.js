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
//
// Edge cases this file is deliberate about (see the audit in AGENTS history):
//   * the tool is per-worktree: multi-root workspaces resolve the project that
//     owns the active file, not blindly folders[0]
//   * a session left behind by a crashed tool is detected at activation and
//     cleared, so the status bar never shows a ghost "live"
//   * stop→start races are rejected for a settle window (Windows keeps the
//     binary locked for a moment after kill)
//   * the framed page must be able to run its own scripts: a webview CSP with
//     script-src 'none' left the canvas poller dead (black panel, live host)
//   * the framed URL is re-checked while polling; a port change reloads the
//     frame instead of silently pointing at a dead origin

const vscode = require('vscode');
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');

const EXT_ID = 'mygo.mygo-preview';
const FUNC_RE = /^\s*func(?:\s+\([^)]*\)\s*)?\s*([A-Z]\w*)\s*\(/;
const SETTLE_MS = 1200; // Windows keeps a killed binary locked for a moment

const INITIAL_RESTART_DELAY = 1000;
const MAX_RESTART_DELAY = 30000;
let proc = undefined;
let procRoot = undefined;    // the worktree the tool was started for
let stoppingUntil = 0;       // timestamp: reject startPreview while stopping
let starting = false;
let userStopped = false;     // a deliberate stop mutes auto-start and auto-restart
let restartDelay = INITIAL_RESTART_DELAY;
let panel = undefined;
let panelUrl = undefined;    // the URL the panel's iframe holds
let statusItem = undefined;
let pollTimer = undefined;
let restartTimer = undefined;   // pending crash-restart countdown
let autoStartTimer = undefined; // maybeAutoStart's delayed spawn
let lifecycleEpoch = 0;        // bumped by stop/deactivate; invalidates in-flight starts
let disposed = false;          // extension deactivated: never spawn again
let atChild = undefined;        // a running -at child (killed if stuck / on exit)
let atRun = 0;                  // -at spawn counter; stale exit handlers must not clear the new run's guard
let lastBuildErr = '';
let out = undefined;

// lensCache: CodeLens providers run on every scroll; scanning a 10k-line file
// each time is waste. Keyed by document version, invalidated on edit.
const lensCache = new Map();

function toolHome() {
  return path.join(process.env.LOCALAPPDATA ?? process.env.HOME ?? '.', 'mygo-preview', 'bin');
}

function goPlatform() {
  const os = { win32: 'windows', darwin: 'darwin', linux: 'linux' }[process.platform] ?? process.platform;
  const arch = { x64: 'amd64', arm64: 'arm64' }[process.arch] ?? process.arch;
  return `${os}_${arch}`;
}

function exeSuffix() {
  return process.platform === 'win32' ? '.exe' : '';
}

function extVersion() {
  const ext = vscode.extensions.getExtension(EXT_ID);
  return ext ? ext.packageJSON.version : '0.0.0';
}

function installTool() {
  const version = extVersion();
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

function configuredToolPath() {
  const raw = vscode.workspace.getConfiguration('mygoPreview').get('toolPath', '');
  if (!raw) return undefined;
  return raw.replace(/\$\{workspaceFolder\}/g, (vscode.workspace.workspaceFolders?.[0]?.uri.fsPath ?? '.'));
}

// resolveTool returns the executable to spawn: an explicit toolPath when set
// (with a clear error when it does not exist), else the bundled copy.
function resolveTool() {
  const override = configuredToolPath();
  if (override) {
    if (!fs.existsSync(override)) {
      throw new Error(`mygoPreview.toolPath points at a missing file: ${override}`);
    }
    return override;
  }
  return installTool();
}

// addr strips a protocol if the user typed one: "http://127.0.0.1:5180" would
// otherwise glue into "http://http://…" everywhere.
function addr() {
  let a = vscode.workspace.getConfiguration('mygoPreview').get('addr', '127.0.0.1:5180');
  a = a.replace(/^https?:\/\//, '').replace(/\/+$/, '');
  return a;
}

function baseUrl() {
  return 'http://' + addr();
}

function log(line) {
  if (!out) {
    out = vscode.window.createOutputChannel('mygo preview');
  }
  out.appendLine(line);
  // The Output channel is not discoverable from outside the window; a file
  // log makes field diagnosis (why did follow stop?) possible without asking
  // the user to copy screenshots. Capped by the append itself being rare.
  try {
    fs.appendFileSync(
      path.join(process.env.TEMP ?? process.env.TMP ?? '.', 'mygo-preview-ext.log'),
      `${new Date().toISOString()} ${line}\n`);
  } catch { /* logging must never break the extension */ }
}

// The project that owns a file: multi-root workspaces must not assume
// folders[0]. Falls back to the first folder (or undefined for a lone file).
function projectOf(uri) {
  const folders = vscode.workspace.workspaceFolders ?? [];
  if (!folders.length) return undefined;
  if (uri) {
    const wf = vscode.workspace.getWorkspaceFolder(uri);
    if (wf) return wf;
  }
  // No file to go by (starting without an editor): prefer a folder that has a
  // preview session or a go.mod — both mark a mygo project.
  for (const f of folders) {
    try {
      if (fs.existsSync(path.join(f.uri.fsPath, 'go.mod'))) return f;
    } catch { /* unreadable folder: skip */ }
  }
  return folders[0];
}

function sessionPathFor(folderUri) {
  return path.join(folderUri.fsPath, '.mygopreview', 'session.json');
}

function isLoopbackPreviewUrl(raw) {
  try {
    const u = new URL(raw);
    return (u.protocol === 'http:' || u.protocol === 'https:') &&
      ['127.0.0.1', '[::1]', 'localhost'].includes(u.hostname);
  } catch {
    return false;
  }
}

function readSession(uri) {
  const f = projectOf(uri);
  if (!f) return undefined;
  try {
    const s = JSON.parse(fs.readFileSync(sessionPathFor(f), 'utf8'));
    if (!s.url || !isLoopbackPreviewUrl(s.url)) return undefined;
    return s;
  } catch {
    return undefined;
  }
}

function readSessionUrl(uri) {
  const s = readSession(uri);
  return s ? s.url.replace(/\/$/, '') : undefined;
}

// A loopback URL answering /api/stats with the preview schema is a live
// preview. HTTP 404/500 (another service on the configured port) and HTML
// responses must never count as ready.
async function probePreview(url, timeoutMs = 1500) {
  if (!isLoopbackPreviewUrl(url)) return false;
  try {
    const res = await fetch(url.replace(/\/$/, '') + '/api/stats', { signal: AbortSignal.timeout(timeoutMs) });
    if (!res.ok) return false;
    const s = await res.json();
    return !!s && typeof s.w === 'number' && typeof s.h === 'number' &&
      typeof s.buildErr === 'string' && typeof s.reloads === 'number';
  } catch {
    return false;
  }
}

// The URL the UI should frame: a live server's session file (essential with
// -addr 127.0.0.1:0) wins; the configured address is only a fallback when it
// has a concrete port.
function previewUrl() {
  const fromSession = readSessionUrl(procRoot?.uri) ??
    readSessionUrl(vscode.window.activeTextEditor?.document.uri);
  if (fromSession) return fromSession;
  if (/(^|:)0$/.test(addr())) return undefined;
  return baseUrl();
}

function activate(context) {
  statusItem = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Right, 100);
  statusItem.command = 'mygoPreview.show';
  context.subscriptions.push(statusItem);

  // The output channel is a Disposable: without pushing it here every
  // extension reload leaks one.
  out = vscode.window.createOutputChannel('mygo preview');
  context.subscriptions.push(out);

  context.subscriptions.push(
    vscode.commands.registerCommand('mygoPreview.start', () => startPreview()),
    vscode.commands.registerCommand('mygoPreview.stop', () => stopPreview()),
    vscode.commands.registerCommand('mygoPreview.show', () => showPanel()),
    vscode.commands.registerCommand('mygoPreview.previewCursorView', () => previewCursorView(false)),
    vscode.commands.registerCommand('mygoPreview.previewViewAt', (uri, line) => previewViewAt(uri, line)),
    vscode.languages.registerCodeLensProvider(
      { language: 'go', scheme: 'file' }, new MygoCodeLensProvider()),
  );

  // A session left behind by a crashed/killed tool makes readSessionUrl look
  // alive while nothing answers. Ping once: a dead session file is removed so
  // the status bar never shows a ghost "live".
  const activeFolder = mygoWorkspaceForActive() ?? projectOf();
  const startupEpoch = lifecycleEpoch;
  const url = readSessionUrl(activeFolder?.uri);
  if (url) {
    probePreview(url, 2000).then((alive) => {
      if (startupEpoch !== lifecycleEpoch || disposed) return;
      if (alive) {
        if (proc && !proc.killed) return;
        procRoot = activeFolder;
        startPolling();
        showPanel(true);
        return;
      }
      // Only remove the exact dead session we probed: a new preview may have
      // replaced it while the probe was in flight.
      const cur = readSession(activeFolder?.uri);
      if (cur && cur.url.replace(/\/$/, '') === url) {
        const f = sessionPathFor(activeFolder);
        if (f) fs.rmSync(f, { force: true });
        log(`cleared a stale session (${url} did not answer)`);
      }
    });
  }

  startFollow();

  // The Flutter-previewer contract, all of it: in a mygo project the preview
  // is simply there when VSCode opens. No hotkey, no command — the designer
  // never starts anything. Guarded so "started by the user" is never fought
  // over: a deliberate stop disables auto-start for this session.
  maybeAutoStart();
  context.subscriptions.push(
    vscode.workspace.onDidChangeWorkspaceFolders(() => maybeAutoStart()),
  );
}

// sessionAlive pings a folder's published session.json: an answering URL
// means a preview is already serving the project (started from a terminal,
// another window or another editor) and our own spawn would only fight it.
async function sessionAlive(folderUri, timeoutMs = 1500) {
  if (!folderUri) return false;
  const s = readSession(folderUri);
  return !!s && await probePreview(s.url, timeoutMs);
}

// maybeAutoStart starts the preview when the workspace is a mygo project and
// no preview is running for it. Detected by go.mod plus a mygo dependency —
// the same signal importsMygoUI checks per file, but at the module level.
async function maybeAutoStart() {
  if (!vscode.workspace.getConfiguration('mygoPreview').get('autoStart', true)) return;
  if (proc && !proc.killed) return;
  if (userStopped) return;
  const folder = mygoWorkspaceForActive();
  if (!folder) return;
  const epoch = lifecycleEpoch;
  // An externally started preview owns this project's session already:
  // spawning a second tool means two hosts fighting over one port.
  if (await sessionAlive(folder.uri)) {
    if (epoch !== lifecycleEpoch || disposed) return;
    // Follow the active editor to its own project even when that project is
    // served by an already-running external preview.
    if (!proc || proc.killed) {
      procRoot = folder;
      startPolling();
      showPanel(true);
    }
    log(`auto-start skipped: ${folder.name} already has a live preview session`);
    return;
  }
  // A few hundred ms in: let VSCode finish opening folders before spawning.
  if (autoStartTimer) clearTimeout(autoStartTimer);
  autoStartTimer = setTimeout(async () => {
    autoStartTimer = undefined;
    if (epoch !== lifecycleEpoch || disposed || userStopped || (proc && !proc.killed) || !folderIsMygo(folder)) return;
    if (await sessionAlive(folder.uri)) { // appeared while we waited
      if (epoch !== lifecycleEpoch || disposed || userStopped) return;
      if (!proc || proc.killed) {
        procRoot = folder;
        startPolling();
        showPanel(true);
      }
      return;
    }
    // stopPreview/deactivate may have happened during the probe; do not
    // resurrect a deliberately stopped preview after the settle window.
    if (epoch !== lifecycleEpoch || disposed || userStopped ||
        (proc && !proc.killed) || !folderIsMygo(folder)) return;
    startPreview(folder);
  }, 500);
}

// isMygoWorkspace reports whether the first mygo-looking folder exists: a
// go.mod that requires mygo. Multi-root: the first matching folder wins (the
// tool supports several projects in one process, but one preview per window
// keeps the panel and status bar unambiguous).
function isMygoWorkspace() {
  for (const f of vscode.workspace.workspaceFolders ?? []) {
    if (folderIsMygo(f)) return f;
  }
  return undefined;
}

function folderIsMygo(f) {
  try {
    return /mygo/i.test(fs.readFileSync(path.join(f.uri.fsPath, 'go.mod'), 'utf8'));
  } catch { return false; }
}

function mygoWorkspaceForActive() {
  const uri = vscode.window.activeTextEditor?.document.uri;
  if (uri) {
    const wf = vscode.workspace.getWorkspaceFolder(uri);
    if (wf && folderIsMygo(wf)) return wf;
  }
  return isMygoWorkspace();
}

function deactivate() {
  disposed = true;
  lifecycleEpoch++;
  stopFollow();
  stopPolling();
  if (restartTimer) { clearTimeout(restartTimer); restartTimer = undefined; }
  if (autoStartTimer) { clearTimeout(autoStartTimer); autoStartTimer = undefined; }
  if (proc && !proc.killed) proc.kill(); // the tool takes its host down with it
  proc = undefined;
  procRoot = undefined;
  killAtChild();
}

// handleCrash cleans up after the tool died (exit or spawn error) and
// schedules a restart with backoff, so a permanently broken setup (port
// stolen, binary corrupt) does not spin. Deliberate stops and the settle
// window mute it: the UI is already in the state the user asked for.
function handleCrash(code) {
  if (!proc) return; // already cleaned up (spawn 'error' ran before 'exit')
  const root = procRoot;
  proc = undefined;
  procRoot = undefined;
  stopPolling();
  if (Date.now() < stoppingUntil) return;
  if (userStopped) return;
  const delay = restartDelay;
  restartDelay = Math.min(restartDelay * 2, MAX_RESTART_DELAY);
  statusItem.text = `$(sync~spin) mygo: restarting in ${Math.round(delay / 1000)}s`;
  statusItem.command = 'mygoPreview.start';
  restartTimer = setTimeout(() => {
    restartTimer = undefined;
    if (userStopped || (proc && !proc.killed)) return;
    // Do not reset here: only a healthy start (waitSession succeeded) resets
    // the backoff. Resetting before start made every crash wait exactly 1 s.
    startPreview(root);
  }, delay);
}

// --- starting/stopping the tool -------------------------------------------

function folderForTarget(target) {
  // A WorkspaceFolder (from auto-start) is already the explicit choice.
  if (target && target.uri && target.uri.fsPath && target.name) return target;
  const uri = target && target.fsPath ? target : vscode.window.activeTextEditor?.document.uri;
  if (uri) {
    const wf = vscode.workspace.getWorkspaceFolder(uri);
    if (wf) return wf;
  }
  return projectOf(undefined);
}

async function startPreview(target) {
  if (Date.now() < stoppingUntil) {
    vscode.window.showInformationMessage('mygo preview: the previous instance is still shutting down; try again in a second');
    return;
  }
  if (starting) return;
  starting = true;
  const epoch = lifecycleEpoch;
  try {
    let tool;
    try {
      tool = resolveTool();
    } catch (e) {
      vscode.window.showErrorMessage(`mygo preview: ${e.message}`);
      return;
    }
    // Which worktree to preview: an explicit target, else the project that
    // owns the active editor (not blindly the first workspace folder).
    const folder = folderForTarget(target);
    if (!folder) {
      vscode.window.showErrorMessage('mygo preview: open a folder (not a single file) to start the preview');
      return;
    }
    if (proc && !proc.killed) {
      const sameRoot = procRoot && folder && procRoot.uri.fsPath === folder.uri.fsPath;
      if (sameRoot) {
        showPanel();
        return;
      }
      // Multi-root: following a file in another workspace folder replaces the
      // one-preview-per-window host. Stop it without marking userStopped.
      const old = proc;
      proc = undefined;
      procRoot = undefined;
      old.kill();
      killAtChild();
      stopFollow();
      stopPolling();
    }
    if (epoch !== lifecycleEpoch || disposed) return;
    // A preview started in a terminal (or by another editor window) owns the
    // project's session. Adopt it instead of spawning a second tool that
    // would fight over the same session and port.
    if (await sessionAlive(folder.uri)) {
      if (epoch !== lifecycleEpoch || disposed) return;
      log(`start deferred: ${folder.name} already has a live preview session`);
      procRoot = folder;
      startPolling();
      showPanel();
      return;
    }
    if (epoch !== lifecycleEpoch || disposed) return;
    const args = ['-open=false', '-addr', addr(), folder.uri.fsPath];
    log(`starting: ${tool} ${args.join(' ')}`);
    // Any session file left here is stale: sessionAlive just said no live
    // preview answers it. Removing it keeps waitSession from mistaking the
    // previous host for this spawn.
    fs.rmSync(sessionPathFor(folder), { force: true });
    const child = spawn(tool, args, { cwd: folder.uri.fsPath });
    proc = child;
    procRoot = folder;
    child.stdout.on('data', (d) => log(d.toString().trimEnd()));
    child.stderr.on('data', (d) => log(d.toString().trimEnd()));
    child.on('error', (e) => {
      log(`preview failed to start: ${e.message}`);
      if (proc !== child) return;
      vscode.window.showErrorMessage(`mygo preview: ${e.message}`);
      // A spawn error may never be followed by 'exit' (ENOENT): clean up and
      // restart here, exactly like a crash, or every later startPreview bails
      // at `if (proc && !proc.killed)` on the zombie handle forever.
      handleCrash(-1);
    });
    child.on('exit', (code) => {
      log(`preview exited (${code})`);
      // stop→start may already have installed a newer tool; an old child's
      // exit must not clear or restart the new one.
      if (proc !== child) return;
      handleCrash(code);
    });
    // The folder this spawn belongs to, not whatever projectOf(undefined)
    // would guess: multi-root workspaces must wait on their own session.
    const url = await waitSession(30, folder.uri, child);
    if (epoch !== lifecycleEpoch || disposed) return;
    if (!url) {
      // Two cases: the tool died during the wait (the exit handler already
      // scheduled a restart — saying "not ready" would just be noise the
      // user cannot act on), or the tool is genuinely wedged (tell the user).
      if (proc !== child) {
        log('start abandoned: the tool exited while waiting for the host');
        return;
      }
      vscode.window.showErrorMessage('mygo preview: did not become ready in 30s (see the mygo preview output channel)');
      return;
    }
    restartDelay = INITIAL_RESTART_DELAY; // healthy start: crash backoff resets
    startPolling();
    statusItem.command = 'mygoPreview.show';
    showPanel();
  } finally {
    starting = false;
  }
}

function stopPreview() {
  lifecycleEpoch++;
  stopFollow();
  stopPolling();
  // A deliberate stop: auto-start stays off until the session ends, so the
  // user's "stop" is respected instead of the tool resurrecting under them.
  userStopped = true;
  stoppingUntil = Date.now() + SETTLE_MS;
  if (proc && !proc.killed) {
    proc.kill(); // the tool takes its host down with it (stdin watchdog)
  }
  proc = undefined;
  procRoot = undefined;
  restartDelay = INITIAL_RESTART_DELAY; // and no crash-restart either
  if (restartTimer) { clearTimeout(restartTimer); restartTimer = undefined; }
  statusItem.text = '$(debug-stop) mygo: stopped';
  statusItem.command = 'mygoPreview.show';
}

async function waitSession(seconds, uri, child = proc) {
  const deadline = Date.now() + seconds * 1000;
  while (Date.now() < deadline) {
    // The tool dying during the wait must not leave the caller hanging for
    // the full timeout: the exit handler owns the restart decision.
    if (!child || proc !== child) return undefined;
    const s = readSession(uri);
    // session.json is written by the host with the manager PID; matching it
    // proves the file belongs to this spawn rather than a stale/other host.
    if (s && s.manager === child.pid && s.url) {
      const url = s.url.replace(/\/$/, '');
      if (await probePreview(url, 1200)) return url;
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
    if (document.languageId !== 'go') return [];
    const key = `${document.uri.toString()}@${document.version}`;
    const hit = lensCache.get(key);
    if (hit) return hit;
    const text = document.getText();
    if (!importsMygoUI(text)) {
      lensCache.set(key, []);
      return [];
    }
    const lenses = [];
    for (const v of findViewFunctions(text)) {
      const range = new vscode.Range(v.line, 0, v.line, 0);
      lenses.push(new vscode.CodeLens(range, {
        title: '$(eye) Preview',
        command: 'mygoPreview.previewViewAt',
        arguments: [document.uri, v.line + 1],
      }));
    }
    lensCache.set(key, lenses);
    // Keep the cache bounded: a long session over many files should not grow
    // it without limit (each entry is small, but hygiene is free here).
    if (lensCache.size > 64) {
      const first = lensCache.keys().next().value;
      lensCache.delete(first);
    }
    return lenses;
  }
}

// --- the webview panel -----------------------------------------------------

function showPanel(quiet) {
  const url = previewUrl();
  if (!url) {
    if (!quiet) {
      vscode.window.showInformationMessage('mygo preview is not running. Start it first (alt+shift-p).');
    }
    return;
  }
  if (panel) {
    if (panelUrl !== url) { // the tool moved ports: reframe instead of a dead origin
      panelUrl = url;
      panel.webview.html = html(url);
    }
    panel.reveal(vscode.ViewColumn.Beside, true); // keep editor focus
    return;
  }
  panel = vscode.window.createWebviewPanel(
    'mygoPreview',
    'mygo preview',
    { viewColumn: vscode.ViewColumn.Beside, preserveFocus: true },
    { enableScripts: true, retainContextWhenHidden: true }
  );
  panelUrl = url;
  panel.webview.html = html(url);
  panel.onDidDispose(() => { panel = undefined; panelUrl = undefined; });
}

// The preview page is served by the tool itself (canvas + input plumbing);
// the webview frames it.
//
// No CSP meta here on purpose. VSCode injects its own per-webview CSP, and an
// extension-provided `default-src 'none'` was applied to the webview document
// in a way that kept the framed page's scripts from running in the field: the
// panel went black while the host behind it was healthy (frame=0 forever,
// while the same URL in a plain browser rendered fine). The frame is plain
// loopback HTTP started by the extension itself; the user's own VSCode CSP
// settings still apply on top.
//
// No top-level liveness probe either: the webview document's own fetch to the
// http origin is blocked by the webview source policy, so a probe reports
// "down" while the framed page (same origin as the host) renders happily —
// a false alarm covering a working preview. The framed page shows its own
// connection state, and the status bar polls the host from the extension
// process, which is where a real outage is visible.
function html(url) {
  // The URL is interpolated into markup and handed to the webview: only a
  // plain-text http(s) loopback origin belongs here, never arbitrary text
  // that could carry attributes or a different scheme.
  let parsed;
  try {
    parsed = new URL(url);
  } catch {
    log(`refused to frame a non-URL: ${url}`);
    return `<!doctype html><html><body style="margin:0;background:#14161d;color:#b6bccb;font:13px sans-serif;display:grid;place-items:center;height:100%">mygo preview: invalid preview URL</body></html>`;
  }
  const loopback = ['127.0.0.1', '[::1]', 'localhost'];
  if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || !loopback.includes(parsed.hostname)) {
    log(`refused to frame a non-loopback origin: ${url}`);
    return `<!doctype html><html><body style="margin:0;background:#14161d;color:#b6bccb;font:13px sans-serif;display:grid;place-items:center;height:100%">mygo preview: not a loopback preview URL</body></html>`;
  }
  const safeUrl = parsed.toString().replace(/&/g, '&amp;').replace(/"/g, '&quot;');
  return `<!doctype html>
<html><head><meta charset="utf-8">
<style>
html,body{margin:0;height:100%;background:#14161d}
iframe{width:100%;height:100%;border:0;display:block}
</style></head>
<body><iframe src="${safeUrl}" allow="pointer-lock"></iframe></body></html>`;
}

// --- view under the cursor --------------------------------------------------

// previewCursorView runs the tool's -at command for the active editor: the
// tool resolves the enclosing view function and switches the running preview
// to it in-process. Nothing is compiled, so this is cheap enough to mash.
// silent=true (auto-follow) keeps failures quiet: a cursor parked in a
// non-view function is normal, not an error worth a popup.
let atRunningSince = 0;
let pendingFollow = false;
// killAtChild stops a running -at child, if any: a stuck one (hung pipe,
// antivirus scan of the exe) must be killed before a respawn, not left to
// accumulate concurrent children. Bumping atRun invalidates every callback
// belonging to the killed child, not just the next spawn's.
function killAtChild() {
  atRun++;
  if (atChild) {
    try { atChild.kill(); } catch { /* already gone */ }
    atChild = undefined;
    atRunningSince = 0;
  }
}

function drainPendingFollow() {
  if (!pendingFollow) return;
  pendingFollow = false;
  if (!vscode.workspace.getConfiguration('mygoPreview').get('autoFollowCursor', false)) return;
  previewCursorView(true);
}

// spawnAt is the single owner of -at child lifecycles: both CodeLens and
// auto-follow use it, older callbacks are ignored by generation, and the
// latest pending cursor target runs after the current command exits.
function spawnAt(file, line, root, tool, opts = {}) {
  killAtChild();
  const run = ++atRun;
  const child = spawn(tool, ['-at', file, '-line', String(line)], { cwd: root });
  atChild = child;
  atRunningSince = Date.now();
  let text = '';
  child.stdout.on('data', (d) => { text += d; });
  child.stderr.on('data', (d) => { text += d; });
  let finished = false;
  const done = (code, errMsg) => {
    if (finished || run !== atRun) return; // a newer -at run owns the guard now
    finished = true;
    if (atChild === child) {
      atChild = undefined;
      atRunningSince = 0;
    }
    text = text.trim();
    log(`-at ${path.basename(file)}${opts.lineSuffix ? ':' + line : ''} → ${text || errMsg || `exit ${code}`}`);
    if (code !== 0) {
      if (!opts.silent) {
        if (opts.popup) {
          vscode.window.showWarningMessage(`mygo preview: ${text || errMsg || 'that line is not inside a view function'}`);
        } else {
          statusItem.text = '$(error) mygo: not a view here';
        }
      }
      drainPendingFollow();
      return;
    }
    const viewName = text.replace('previewing ', '').replace(/\s*\([^)]*ms\)\s*$/, '');
    statusItem.text = `$(eye) ${viewName}`;
    if (panel) {
      panel.title = `mygo: ${viewName.split('/').pop()}`;
    }
    if (opts.reveal) showPanel();
    else refreshPanelFrame();
    drainPendingFollow();
  };
  child.on('error', (e) => done(-1, e.message)); // ENOENT etc.: no exit follows
  child.on('exit', (code) => done(code));
}

async function previewCursorView(silent) {
  const editor = vscode.window.activeTextEditor;
  if (!editor || editor.document.languageId !== 'go') return;
  const owner = projectOf(editor.document.uri) ?? projectOf();
  if (!proc || proc.killed || (owner && procRoot && owner.uri.fsPath !== procRoot.uri.fsPath)) {
    // Auto-follow starts the preview itself: that is the Flutter-previewer
    // contract (open the project, the preview is just there). startPreview
    // is re-entrancy guarded; failures surface in the status bar, so a
    // broken setup does not spam popups from cursor moves.
    await startPreview(owner ?? editor.document.uri);
    if ((!proc || proc.killed) && !readSessionUrl(procRoot?.uri)) return;
  }
  // A stuck -at child (hung pipe, antivirus scan of the exe) must not wedge
  // auto-follow forever: 10s is generous for a command that normally takes
  // ~50ms, after that the child is killed so a fresh one can take over.
  if (atChild && Date.now() - atRunningSince < 10000) {
    // Latest target wins: remember that another follow is needed and run it
    // when the in-flight -at completes instead of dropping the cursor move.
    pendingFollow = true;
    return;
  }
  const file = editor.document.uri.fsPath;
  let tool;
  try {
    tool = resolveTool();
  } catch (e) {
    if (!silent) vscode.window.showErrorMessage(`mygo preview: ${e.message}`);
    return;
  }
  const root = (projectOf(editor.document.uri) ?? projectOf())?.uri.fsPath ?? path.dirname(file);
  spawnAt(file, editor.selection.active.line + 1, root, tool, { silent: !!silent });
}

// previewViewAt is the CodeLens entry point: the lens already knows the
// function's line, and clicking it starts the preview first if needed —
// the WPF-designer flow, one click from code to pixels.
async function previewViewAt(uri, line) {
  const owner = projectOf(uri) ?? projectOf();
  if (!proc || proc.killed || (owner && procRoot && owner.uri.fsPath !== procRoot.uri.fsPath)) {
    await startPreview(owner ?? uri);
    if ((!proc || proc.killed) && !readSessionUrl(procRoot?.uri)) return;
  }
  const file = uri.fsPath;
  let tool;
  try {
    tool = resolveTool();
  } catch (e) {
    vscode.window.showErrorMessage(`mygo preview: ${e.message}`);
    return;
  }
  const root = (projectOf(uri) ?? projectOf())?.uri.fsPath ?? path.dirname(file);
  pendingFollow = false; // an explicit CodeLens click supersedes auto-follow
  spawnAt(file, line, root, tool, { popup: true, reveal: true, lineSuffix: true });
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
let followTimer = undefined; // guards double-registration of the event handlers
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
    cancelPrebuildOffer(doc.uri);
    clearPrebuildBuffer(doc.uri);
    scheduleFollow(600); // after the tool settles (patch or recompile)
  });
  vscode.workspace.onDidCloseTextDocument((doc) => {
    if (doc.languageId === 'go') {
      cancelPrebuildOffer(doc.uri);
      clearPrebuildBuffer(doc.uri);
    }
  });
  vscode.workspace.onDidChangeTextDocument((e) => {
    if (e.document.languageId !== 'go' || !e.contentChanges.length) return;
    if (!vscode.workspace.getConfiguration('mygoPreview').get('prebuildUnsaved', true)) return;
    schedulePrebuildOffer(e.document);
  });
  vscode.workspace.onDidOpenTextDocument((doc) => {
    if (doc.languageId !== 'go' || !doc.isDirty) return;
    if (!vscode.workspace.getConfiguration('mygoPreview').get('prebuildUnsaved', true)) return;
    schedulePrebuildOffer(doc);
  });
}
function stopFollow() {
  if (followPending) { clearTimeout(followPending); followPending = undefined; }
  pendingFollow = false;
  for (const t of prebuildOffers.values()) clearTimeout(t);
  prebuildOffers.clear();
}

// --- speculative prebuild of unsaved buffers --------------------------------
// Typing produces a stream of document changes. The tool's own debounce is
// 400 ms; posting at most one offer per file per 500 ms of quiet keeps the
// control channel quiet too. Saving cancels a pending offer (the saved
// content is already what the tool watches on disk).
const prebuildOffers = new Map();
function schedulePrebuildOffer(doc) {
  if (!proc || proc.killed) return;
  if (doc.uri.scheme !== 'file') return;
  // The tool only prebuilds sources of the project it previews.
  const owner = projectOf(doc.uri);
  if (!owner || !procRoot || owner.uri.toString() !== procRoot.uri.toString()) return;
  const key = doc.uri.toString();
  const prev = prebuildOffers.get(key);
  if (prev) clearTimeout(prev);
  prebuildOffers.set(key, setTimeout(() => {
    prebuildOffers.delete(key);
    if (!proc || proc.killed) return;
    const url = readSessionUrl(doc.uri);
    if (!url) return;
    fetch(url + '/api/buffer', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ file: doc.uri.fsPath, text: doc.getText() }),
      signal: AbortSignal.timeout(3000),
    }).then((r) => {
      if (!r.ok) log(`prebuild offer rejected: HTTP ${r.status}`);
    }).catch(() => { /* host restarting: the next edit offers again */ });
  }, 500));
}
function clearPrebuildBuffer(uri) {
  if (!proc || proc.killed) return;
  const url = readSessionUrl(uri);
  if (!url) return;
  fetch(url + '/api/buffer', {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ file: uri.fsPath, clear: true }),
    signal: AbortSignal.timeout(3000),
  }).catch(() => { /* host restarting: the tool already restarted with no buffers */ });
}
function cancelPrebuildOffer(uri) {
  const key = uri.toString();
  const t = prebuildOffers.get(key);
  if (t) { clearTimeout(t); prebuildOffers.delete(key); }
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
  const url = readSessionUrl(procRoot?.uri);
  if (!url) {
    statusItem.text = '$(debug-stop) mygo: stopped';
    statusItem.backgroundColor = undefined;
    return;
  }
  try {
    const res = await fetch(url + '/api/stats', { signal: AbortSignal.timeout(2000) });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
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
    // The tool may have moved ports across a restart (-addr :0): reframe the
    // panel instead of pointing at a dead origin forever.
    const live = url.replace(/\/$/, '');
    if (panel && panelUrl && panelUrl !== live) {
      panelUrl = live;
      panel.webview.html = html(live);
    }
  } catch {
    statusItem.text = '$(plug) mygo: offline';
    statusItem.backgroundColor = undefined;
  }
}

module.exports = { activate, deactivate };
