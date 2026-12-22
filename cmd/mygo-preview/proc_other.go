//go:build !windows

package main

import "os/exec"

// configureChildProcess is a no-op off Windows: the console-less process
// attribute is a Windows implementation detail.
func configureChildProcess(cmd *exec.Cmd) {}
