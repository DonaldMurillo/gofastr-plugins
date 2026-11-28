//go:build !unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
)

func ownChildGroup(*exec.Cmd) {}

func terminateChild(cmd *exec.Cmd) error {
	return cmd.Process.Signal(os.Interrupt)
}

func killChildGroup(cmd *exec.Cmd) {
	if runtime.GOOS == "windows" {
		tool := "taskkill.exe"
		if root := os.Getenv("SystemRoot"); root != "" {
			tool = filepath.Join(root, "System32", tool)
		}
		_ = exec.Command(tool, "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
	_ = cmd.Process.Kill()
}
