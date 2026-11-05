//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRepeatPolicy(t *testing.T) {
	at := time.Unix(100, 0)
	t.Run("success immediately repeats; failure waits", func(t *testing.T) {
		p := repeatPolicy{}
		if !p.ready() {
			t.Fatal("initial run not ready")
		}
		p.running = true
		if p.ready() {
			t.Fatal("overlapping run")
		}
		p.running = false
		if !p.ready() {
			t.Fatal("success did not repeat")
		}
		p.failed = true
		if p.ready() {
			t.Fatal("failure repeated")
		}
		p.interrupt(at)
		if p.ready() {
			t.Fatal("did not wait for window")
		}
		p.window = false
		if !p.ready() {
			t.Fatal("failure restart not ready")
		}
	})
	t.Run("window starts at receipt not shutdown completion", func(t *testing.T) {
		p := repeatPolicy{running: true}
		p.interrupt(at)
		if !p.deadline.Equal(at.Add(400 * time.Millisecond)) {
			t.Fatal(p.deadline)
		}
		p.window = false // Timer fires while old execution is still shutting down.
		if p.ready() {
			t.Fatal("overlapping restart")
		}
		p.running = false
		if !p.ready() {
			t.Fatal("shutdown did not release restart")
		}
	})
	for _, delay := range []time.Duration{0, 399 * time.Millisecond, 400 * time.Millisecond, time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			p := repeatPolicy{running: true}
			p.interrupt(at)
			// Even if the timer has already been selected, a queued second interrupt
			// must be judged using its receipt timestamp.
			p.window = false
			p.interrupt(at.Add(delay))
			if p.exiting != (delay < interruptWindow) {
				t.Fatalf("exiting=%v", p.exiting)
			}
		})
	}
}

func waitFor(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", description)
}
func fileText(path string) string { data, _ := os.ReadFile(path); return string(data) }

// Exercise the real CLI and os/signal delivery, not a shell mock. Each ror gets
// a foreground-style group; its executions must be in different groups.
func TestRepeatCLI(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "ror")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	t.Run("help", func(t *testing.T) {
		out, err := exec.Command(binary, "+help").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "-R") || !strings.Contains(string(out), "400ms") {
			t.Fatalf("help: %v: %s", err, out)
		}
	})
	t.Run("normal execution still exits on failure", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "ror.kdl"), []byte(`task foo { cmd "exit 7" }`), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "foo")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || strings.Count(string(out), "Error:") != 1 {
			t.Fatalf("normal failure: %v: %s", err, out)
		}
	})
	start := func(t *testing.T, kdl, script string) (*exec.Cmd, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "ror.kdl"), []byte(kdl), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "task.sh"), []byte("echo $$ > execution-pid\n"+script), 0600); err != nil {
			t.Fatal(err)
		}
		log, err := os.Create(filepath.Join(dir, "output"))
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "-R", "foo")
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Stdout, cmd.Stderr = log, log
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			pid, _ := strconv.Atoi(strings.TrimSpace(fileText(filepath.Join(dir, "execution-pid"))))
			if pid > 0 {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
			_ = cmd.Process.Kill()
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			log.Close()
		})
		return cmd, dir
	}
	finish := func(t *testing.T, cmd *exec.Cmd) {
		t.Helper()
		result := make(chan error, 1)
		go func() { result <- cmd.Wait() }()
		select {
		case err := <-result:
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 130 {
				t.Fatalf("exit = %v, want 130", err)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("repeat did not exit")
		}
	}
	interrupt := func(t *testing.T, cmd *exec.Cmd, group bool) {
		t.Helper()
		pid := cmd.Process.Pid
		if group {
			pid = -pid
		}
		if err := syscall.Kill(pid, syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("success resets dependencies; failure prints once and waits", func(t *testing.T) {
		cmd, dir := start(t, `task dep { cmd "echo dep >> deps" }
task foo {
 depends { on "dep" }
 cmd "exec sh task.sh"
}
`, `echo run >> runs
[ $(wc -l < runs) -lt 3 ]
`)
		waitFor(t, "third run failed", func() bool {
			return strings.Count(fileText(filepath.Join(dir, "runs")), "run") == 3 && strings.Contains(fileText(filepath.Join(dir, "output")), "Error:")
		})
		if got := strings.Count(fileText(filepath.Join(dir, "deps")), "dep"); got != 3 {
			t.Fatalf("dependencies ran %d times", got)
		}
		time.Sleep(100 * time.Millisecond)
		if got := strings.Count(fileText(filepath.Join(dir, "output")), "Error:"); got != 1 {
			t.Fatalf("errors=%d", got)
		}
		interrupt(t, cmd, false)
		waitFor(t, "restart after failure", func() bool { return strings.Count(fileText(filepath.Join(dir, "runs")), "run") == 4 })
		interrupt(t, cmd, false)
		time.Sleep(40 * time.Millisecond)
		interrupt(t, cmd, false)
		finish(t, cmd)
	})
	for _, group := range []bool{false, true} {
		name := "direct"
		if group {
			name = "terminal-group"
		}
		t.Run(name+" first interrupt waits for shutdown", func(t *testing.T) {
			cmd, dir := start(t, `task foo { cmd "exec sh task.sh" }`, `trap 'echo INT >> signals; sleep 0.7; echo stopped >> events; exit 0' INT
echo $$ > pid
echo started >> events
while :; do sleep 0.05; done
`)
			waitFor(t, "first start", func() bool { return strings.Contains(fileText(filepath.Join(dir, "events")), "started") })
			interrupt(t, cmd, group)
			waitFor(t, "trap receipt", func() bool { return fileText(filepath.Join(dir, "signals")) != "" })
			time.Sleep(450 * time.Millisecond)
			if strings.Count(fileText(filepath.Join(dir, "events")), "started") != 1 {
				t.Fatal("restart before shutdown")
			}
			waitFor(t, "restart", func() bool { return strings.Count(fileText(filepath.Join(dir, "events")), "started") == 2 })
			if fileText(filepath.Join(dir, "signals")) != "INT\n" {
				t.Fatal("duplicate interrupt delivery")
			}
			if got := fileText(filepath.Join(dir, "events")); got != "started\nstopped\nstarted\n" {
				t.Fatalf("events=%q", got)
			}
			interrupt(t, cmd, group)
			time.Sleep(40 * time.Millisecond)
			interrupt(t, cmd, group)
			finish(t, cmd)
		})
	}
	t.Run("second interrupt kills during stubborn shutdown", func(t *testing.T) {
		cmd, dir := start(t, `task foo { cmd "exec sh task.sh" }`, `trap '' INT
echo $$ > pid
sleep 60 &
echo $! > child
wait
`)
		waitFor(t, "child", func() bool { return fileText(filepath.Join(dir, "child")) != "" })
		interrupt(t, cmd, false)
		time.Sleep(40 * time.Millisecond)
		started := time.Now()
		interrupt(t, cmd, false)
		finish(t, cmd)
		if time.Since(started) > time.Second {
			t.Fatal("second interrupt waited for grace timeout")
		}
		for _, name := range []string{"pid", "child"} {
			pid, _ := strconv.Atoi(strings.TrimSpace(fileText(filepath.Join(dir, name))))
			waitFor(t, "process stopped", func() bool {
				// Linux can retain dead grandchildren as zombies until init reaps them.
				stat := fileText(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
				return stat == "" || strings.Contains(stat, ") Z ")
			})
		}
	})
	t.Run("grace timeout bounds shutdown", func(t *testing.T) {
		cmd, dir := start(t, `task foo { cmd "exec sh task.sh" }`, `trap '' INT
echo start >> starts
while :; do sleep 60; done
`)
		waitFor(t, "first start", func() bool { return strings.Count(fileText(filepath.Join(dir, "starts")), "start") == 1 })
		interrupt(t, cmd, false)
		waitFor(t, "bounded restart", func() bool { return strings.Count(fileText(filepath.Join(dir, "starts")), "start") == 2 })
		interrupt(t, cmd, false)
		time.Sleep(40 * time.Millisecond)
		interrupt(t, cmd, false)
		finish(t, cmd)
	})
}
