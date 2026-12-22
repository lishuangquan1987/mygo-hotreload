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
