//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

func configureRepeatProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}
func signalRepeatProcess(pid int, force bool) error {
	signal := syscall.SIGINT
	if force {
		signal = syscall.SIGKILL
	}
	return syscall.Kill(-pid, signal)
}
