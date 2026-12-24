# mygo Preview (VSCode extension)

Design-time preview for [mygo](https://github.com/egoist/mygo) native-UI projects.

The heavy lifting is done by the `mygo-preview` tool (this repository's
`cmd/mygo-preview`): it renders the real UI headlessly through `ui.Tester` and
serves it in the browser. This extension docks that preview inside VSCode and
wires it to your cursor.

## Workflow

The preview behaves like the Flutter widget previewer: **it follows what you
are editing, automatically.**

1. `alt+shift-p` — "mygo: Start Preview" — the extension installs its bundled
   tool on first use (to `%LOCALAPPDATA%/mygo-preview/bin`), runs it as a
   child process, and a preview panel opens beside your editor. **Nothing to
   build, nothing to configure.**
2. Keep the panel docked there. As you move between view functions, the
   preview follows you: opening a view file switches the preview to the view
   under the cursor (~10 ms, in-process, no recompile). Cursor drift within a
   file is debounced; `alt+p` switches on demand if you turn auto-follow off.
3. Edit and save: hot reload as usual (same-length string edits are patched
   into the running image in ~0.4 s; structural edits recompile in ~2 s), and
   after a recompile the preview returns to the view you were editing.

The CodeLens button (`👁 Preview`) above every view function still works —
it is the one-click path when auto-follow is off.

The status bar shows the current view (`eye` icon), a spinner while a build
runs, and a red badge with the compiler error when a build fails — the last
good build keeps serving meanwhile.

## Commands

| Command | Key | What it does |
|---|---|---|
| mygo: Start Preview | `alt+shift-p` | start the tool, open the panel |
| mygo: Stop Preview | — | stop the tool and its host |
| mygo: Show Preview Panel | — | reopen the panel |
| mygo: Preview View Under Cursor | `alt+p` | switch the preview to the enclosing view |

## Settings

| Setting | Default | Meaning |
|---|---|---|
| `mygoPreview.toolPath` | *(empty)* | optional override; empty uses the bundled tool |
| `mygoPreview.addr` | `127.0.0.1:5180` | preview address |
| `mygoPreview.autoFollowCursor` | `true` | follow the cursor automatically (debounced); turn off to use `alt+p` / CodeLens only |
| `mygoPreview.autoStart` | `true` | start the preview when a mygo workspace opens and restart it after a crash |
| `mygoPreview.prebuildUnsaved` | `true` | compile unsaved Go buffers in the background so saving installs the cached build immediately |

## Requirements

A mygo project whose view shape the tool supports (a `NewApp()`-style
constructor plus `(*T).View`, or plain `func(c *ui.Context)` views). The tool
binary itself ships inside this extension — the extension saves Go source
files and previews them, but it does not need a Go toolchain at runtime
(the first preview of a project compiles it, which does use the local Go
toolchain, same as building the project by hand).

The bundled binary currently targets Windows x86-64 (`windows_amd64`); other
platforms need their own `mygo-preview-<GOOS>_<GOARCH>` build via
`mygoPreview.toolPath` (or an unpacked source build).

## Packaging and installing locally (development)

The extension has no build step and no runtime dependencies: `extension.js` is
plain CommonJS, so a `vsce package` produces a `.vsix` that installs offline.
Only the bundled tool binary has to be built first.

From the repository root:

```powershell
# 1) build the tool. The file name must be mygo-preview-<GOOS>_<GOARCH>
#    (+ .exe on Windows) - extension.js's goPlatform() looks for exactly that.
go build -o vscode-ext/bin/mygo-preview-windows_amd64.exe ./cmd/mygo-preview

# 2) package. The first run downloads @vscode/vsce (it needs Node.js 22+).
npm run package --prefix vscode-ext
# -> vscode-ext\mygo-preview-0.3.1.vsix (~12 MB: the 22 MB tool binary compresses)

# 3) install into your VS Code, then reload the window
code --install-extension vscode-ext\mygo-preview-0.3.1.vsix
# in VS Code: "Developer: Reload Window"

# 4) verify
code --list-extensions --show-versions
# -> mygo.mygo-preview@0.3.1
```

The VS Code UI does the same thing: in the Extensions view, `⋯` → *Install
from VSIX…*, pick the file.

The version comes from `package.json` and is part of the `.vsix` file name.
Bump it before releasing: the extension installs the tool as
`mygo-preview-<version>.exe`, so a preview still running from the previous
version cannot hold a lock open (the file name is new). For another platform,
build `mygo-preview-darwin_arm64`, `mygo-preview-darwin_amd64`,
`mygo-preview-linux_amd64`, … (no `.exe`) with `GOOS`/`GOARCH` set; only
`windows_amd64` is committed. `*.vsix` files are git-ignored.

Upgrading is the same install command again (it replaces the extension and
keeps settings); uninstall with
`code --uninstall-extension mygo.mygo-preview`.
