//go:build windows

package main

import (
	"os/exec"
)

func exitCodeFromExitError(ee *exec.ExitError) int {
	code := ee.ExitCode()
	if code < 0 {
		return 1
	}
	return code
}
