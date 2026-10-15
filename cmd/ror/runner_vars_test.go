package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dector/ror/internal"
	"github.com/dector/ror/internal/config"
	rorio "github.com/dector/ror/internal/io"
)

// runVarsTask writes a ror.kdl (replacing __OUT__ with a temp file path),
// runs the "test" task and returns the file contents the command wrote.
func runVarsTask(t *testing.T, kdl string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	path := filepath.Join(t.TempDir(), "ror.kdl")
	content := strings.ReplaceAll(kdl, "__OUT__", out)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	io := rorio.NewIO()
	project := config.ParseProject(io, path)
	if err := runTask(io, "test", project, nil, newExecutionState(), internal.Env{}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

const varsWrite = `printf '%s' '%%hostname%%' > __OUT__`

func TestVarsGlobalInSimpleCommand(t *testing.T) {
	got := runVarsTask(t, `
vars { hostname "hello" }
task test { cmd "`+varsWrite+`" }
`)
	if got != "hello" {
		t.Fatalf("got %q, want %q", got, "hello")
	}
}

func TestVarsTaskOverridesGlobal(t *testing.T) {
	got := runVarsTask(t, `
vars { hostname "hello" }
task test {
  vars { hostname "world" }
  cmd "`+varsWrite+`"
}
`)
	if got != "world" {
		t.Fatalf("got %q, want %q", got, "world")
	}
}

func TestVarsWhereOverridesTask(t *testing.T) {
	got := runVarsTask(t, `
vars { hostname "hello" }
task test {
  vars { hostname "world" }
  cmd "`+varsWrite+`" {
    where hostname="where"
  }
}
`)
	if got != "where" {
		t.Fatalf("got %q, want %q", got, "where")
	}
}

func TestVarsTaskKeepsOtherGlobals(t *testing.T) {
	got := runVarsTask(t, `
vars { hostname "hello"
       domain "example.com" }
task test {
  vars { hostname "world" }
  cmd "printf '%s' \"%%hostname%%.%%domain%%\" > __OUT__"
}
`)
	if got != "world.example.com" {
		t.Fatalf("got %q, want %q", got, "world.example.com")
	}
}

func TestVarsUndefinedLeftAsIs(t *testing.T) {
	got := runVarsTask(t, `
vars { hostname "hello" }
task test { cmd "printf '%s' \"%%missing%%\" > __OUT__" }
`)
	if got != "%%missing%%" {
		t.Fatalf("got %q, want %q", got, "%%missing%%")
	}
}
