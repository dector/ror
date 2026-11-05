package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"time"

	"github.com/dector/ror/internal"
	"github.com/dector/ror/internal/io"
)

const interruptWindow = 400 * time.Millisecond

// repeatPolicy is independent of processes and clocks. A restart requires both
// the interrupt window and the previous execution to have finished.
type repeatPolicy struct {
	running  bool
	failed   bool
	deadline time.Time
	window   bool
	exiting  bool
}

func (p *repeatPolicy) interrupt(at time.Time) {
	if !p.deadline.IsZero() && at.Before(p.deadline) {
		p.exiting = true
		return
	}
	p.failed = false
	p.deadline = at.Add(interruptWindow)
	p.window = true
}
func (p *repeatPolicy) ready() bool {
	return !p.running && !p.failed && !p.window && !p.exiting
}

func repeatTasks(io io.IO, ctx internal.Context) {
	signals := make(chan os.Signal, 16)
	signal.Notify(signals, os.Interrupt)
	defer signal.Stop(signals)
	// Timestamp on receipt, not after the execution's shutdown completes.
	interrupts := make(chan time.Time, 16)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-signals:
				at := time.Now()
				select {
				case interrupts <- at:
				case <-stop:
					return
				}
			case <-stop:
				return
			}
		}
	}()
	code := repeatLoop(io, ctx, interrupts)
	if code != 0 {
		io.Std().Exit(code)
	}
}

func repeatLoop(io io.IO, ctx internal.Context, interrupts <-chan time.Time) int {
	var policy repeatPolicy
	var done <-chan error
	var cancel, force context.CancelFunc
	var interrupted bool
	var timer *time.Timer
	var elapsed <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if policy.exiting && !policy.running {
			return 130
		}
		if policy.ready() {
			runCtx, stopRun := context.WithCancel(context.Background())
			forceCtx, forceRun := context.WithCancel(context.Background())
			cancel, force = stopRun, forceRun
			runIO := repeatIO{IO: io, shell: &repeatShell{Shell: io.Shell(), ctx: runCtx, force: forceCtx}}
			result := make(chan error, 1)
			done = result
			policy.running = true
			interrupted = false
			go func() { result <- runTaskWithDependencies(runIO, ctx) }()
		}
		select {
		case at := <-interrupts:
			policy.interrupt(at)
			if policy.running {
				interrupted = true
				cancel()
			}
			if policy.exiting {
				if policy.running {
					force()
				}
			} else {
				if timer != nil {
					timer.Stop()
				}
				timer = time.NewTimer(time.Until(policy.deadline))
				elapsed = timer.C
			}
		case <-elapsed:
			policy.window = false
			elapsed = nil
		case err := <-done:
			// Cancellation is intentional, not a task failure.
			cancel()
			force()
			policy.running = false
			done = nil
			if err != nil && !interrupted && !errors.Is(err, context.Canceled) {
				printTaskError(io, ctx, err)
				policy.failed = true
			}
		}
	}
}
