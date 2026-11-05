//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dector/ror/internal"
	rorio "github.com/dector/ror/internal/io"
	"github.com/dector/ror/internal/task"
	orderedmap "github.com/wk8/go-ordered-map/v2"
)

func TestRepeatCancelsAllCommandPhases(t *testing.T) {
	for _, phase := range []string{"command", "where", "global vars", "env"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "pid")
			next := filepath.Join(dir, "next")
			blocked := fmt.Sprintf("trap '' INT; echo $$ > %s; sleep 60 & wait", pidFile)
			item := task.Task{Name: "test", Command: "echo unexpected > " + next}
			project := task.Project{Tasks: orderedmap.New[string, task.Task]()}
			switch phase {
			case "command":
				item.Command = blocked
			case "where":
				item.CommandTemplate = &task.CommandTemplate{Template: item.Command, Variables: []task.WhereVariable{{Name: "x", Value: blocked, Type: task.WhereTypeCmd}}}
			case "global vars":
				project.Vars = []task.WhereVariable{{Name: "x", Value: blocked, Type: task.WhereTypeCmd}}
			case "env":
				item.EnvVars = map[string]string{"X": blocked}
				item.EnvDirectives = map[string]task.EnvDirective{"X": {Execute: true}}
			}
			project.Tasks.Set("test", item)
			runCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			forceCtx, force := context.WithCancel(context.Background())
			defer force()
			base := rorio.NewIO()
			io := repeatIO{IO: base, shell: &repeatShell{Shell: base.Shell(), ctx: runCtx, force: forceCtx}}
			done := make(chan error, 1)
			go func() { done <- runTask(io, "test", project, nil, newExecutionState(), internal.Env{}) }()
			waitFor(t, "dynamic subprocess", func() bool { return fileText(pidFile) != "" })
			pid, _ := strconv.Atoi(strings.TrimSpace(fileText(pidFile)))
			t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
			cancel()
			force()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("error=%v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("subprocess did not stop")
			}
			if fileText(next) != "" {
				t.Fatal("execution continued after cancellation")
			}
			// No further dependency/expansion command may start after cancellation.
			if err := io.Shell().RunCommand(exec.Command("sh", "-c", "echo unexpected > "+next)); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if fileText(next) != "" {
				t.Fatal("new command started after cancellation")
			}
		})
	}
}

func TestRepeatCleansBackgroundProcessesOnSuccess(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := repeatShell{Shell: &rorio.RealShell{}, ctx: ctx, force: ctx}
	cmd := exec.Command("sh", "-c", "sleep 60 >/dev/null 2>&1 & echo $! > "+pidFile)
	if err := s.RunCommand(cmd); err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(fileText(pidFile)))
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	waitFor(t, "background child stopped", func() bool {
		stat := fileText(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
		return stat == "" || strings.Contains(stat, ") Z ")
	})
}
