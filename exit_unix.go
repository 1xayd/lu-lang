//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func exitCodeFromExitError(ee *exec.ExitError) int {
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
		if ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ws.ExitStatus()
	}
	code := ee.ExitCode()
	if code < 0 {
		return 1
	}
	return code
}
