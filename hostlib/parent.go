package hostlib

import (
	"io"
	"log"
	"os"
)

// watchParent makes the host die with the tool that started it. The tool
// passes a pipe as the host's stdin (MYGO_PREVIEW_PARENT=1 says so); when the
// tool exits for any reason — Ctrl+C, a crash, a killed terminal — the pipe
// closes, the read returns, and the host goes away with it.
//
// Without this, a killed mygo-preview leaves the host running: it keeps the
// port (the next start fails to bind) and, on Windows, keeps the exe locked
// (the next build cannot replace it).
func watchParent() {
	if os.Getenv("MYGO_PREVIEW_PARENT") == "" {
		return
	}
	go func() {
		io.Copy(io.Discard, os.Stdin)
		log.Print("mygo-preview exited; stopping the preview host")
		os.Exit(0)
	}()
}
