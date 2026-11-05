//go:build !unix

package main

import (
	"fmt"
	"os/exec"
)

func configureRepeatProcess(*exec.Cmd) error {
	return fmt.Errorf("repeat mode requires Unix process groups")
}
func signalRepeatProcess(int, bool) error { return nil }
