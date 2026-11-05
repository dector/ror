package main

import (
	"context"
	"os/exec"
	"sync"
	"time"

	"github.com/dector/ror/internal/io"
)

const shutdownGrace = 2 * time.Second

// repeatIO replaces only the shell, so all expansion commands share the same
// cancellation boundary and the existing IO (including test doubles) is retained.
type repeatIO struct {
	io.IO
	shell io.Shell
}

func (r repeatIO) Shell() io.Shell { return r.shell }

type repeatShell struct {
	io.Shell
	ctx   context.Context
	force context.Context
}

func (s *repeatShell) command(original *exec.Cmd, output bool) ([]byte, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(s.ctx, original.Path, original.Args[1:]...)
	cmd.Args = original.Args
	cmd.Env, cmd.Dir = original.Env, original.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = original.Stdin, original.Stdout, original.Stderr
	// A terminal interrupt reaches ror, not the child group. Forward it exactly
	// once through Cancel, which also works for a signal sent directly to ror.
	if err := configureRepeatProcess(cmd); err != nil {
		return nil, err
	}
	cmd.WaitDelay = shutdownGrace
	var mu sync.Mutex
	var timer *time.Timer
	var stopForce func() bool
	closed := false
	cmd.Cancel = func() error {
		mu.Lock()
		defer mu.Unlock()
		pid := cmd.Process.Pid // os/exec calls Cancel only after Start succeeds.
		kill := func() {
			mu.Lock()
			defer mu.Unlock()
			if !closed {
				_ = signalRepeatProcess(pid, true)
			}
		}
		err := signalRepeatProcess(pid, false)
		timer = time.AfterFunc(shutdownGrace, kill)
		stopForce = context.AfterFunc(s.force, kill)
		return err
	}
	var data []byte
	var err error
	if output {
		data, err = s.Shell.ExecuteCommand(cmd)
	} else {
		err = s.Shell.RunCommand(cmd)
	}
	mu.Lock()
	closed = true
	if timer != nil {
		timer.Stop()
	}
	if stopForce != nil {
		stopForce()
	}
	// A shell can exit while descendants remain (including on success).
	// Do not let these leak into the next iteration.
	if cmd.Process != nil {
		_ = signalRepeatProcess(cmd.Process.Pid, true)
	}
	mu.Unlock()
	if s.ctx.Err() != nil {
		return data, s.ctx.Err()
	}
	return data, err
}
func (s *repeatShell) RunCommand(cmd *exec.Cmd) error               { _, err := s.command(cmd, false); return err }
func (s *repeatShell) ExecuteCommand(cmd *exec.Cmd) ([]byte, error) { return s.command(cmd, true) }
