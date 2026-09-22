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

func envProject(t *testing.T, body string) (rorio.IO, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ror.kdl")
	if err := os.WriteFile(path, []byte("task test {\n cmd \"printf '%s' \\\"$PORT\\\"\"\n"+body+"\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return rorio.NewIO(), path
}

func TestEnvExposeFallback(t *testing.T) {
	cases := []struct{ name, external, want string }{{"nonempty", "9000", "9000"}, {"empty", "", "8080"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PORT", tc.external)
			io, path := envProject(t, "env PORT=\"8080\" {\n expose\n }")
			project := config.ParseProject(io, path)
			task, _ := project.Tasks.Get("test")
			result, err := buildTaskEnv(io, task, internal.Env{})
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, entry := range result {
				if strings.HasPrefix(entry, "PORT=") {
					count++
					if entry != "PORT="+tc.want {
						t.Errorf("got %q", entry)
					}
				}
			}
			if count != 1 {
				t.Fatalf("PORT appears %d times", count)
			}
			// Run through a child shell to check that the resolved value propagates.
			cmdOutput := filepath.Join(t.TempDir(), "port")
			task.Command = "sh -c 'printf %s \"$PORT\" > " + cmdOutput + "'"
			project.Tasks.Set("test", task)
			if err := runTask(io, "test", project, nil, newExecutionState(), internal.Env{}); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(cmdOutput)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("child got %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("unset", func(t *testing.T) {
		t.Setenv("PORT", "")
		if err := os.Unsetenv("PORT"); err != nil {
			t.Fatal(err)
		}
		io, path := envProject(t, "env PORT=\"8080\" {\n expose\n }")
		project := config.ParseProject(io, path)
		task, _ := project.Tasks.Get("test")
		result, err := buildTaskEnv(io, task, internal.Env{})
		if err != nil {
			t.Fatal(err)
		}
		if result[len(result)-1] != "PORT=8080" {
			t.Fatalf("unexpected env: %v", result)
		}
	})
	t.Run("plain fixed", func(t *testing.T) {
		t.Setenv("PORT", "9000")
		io, path := envProject(t, "env PORT=\"8080\"")
		project := config.ParseProject(io, path)
		task, _ := project.Tasks.Get("test")
		result, err := buildTaskEnv(io, task, internal.Env{})
		if err != nil {
			t.Fatal(err)
		}
		if result[len(result)-1] != "PORT=8080" {
			t.Fatalf("unexpected env: %v", result)
		}
	})
}

func TestMergeEnvRemovesOverriddenDuplicates(t *testing.T) {
	got := mergeEnv([]string{"FOO=first", "OTHER=keep", "FOO=second"}, map[string]string{"FOO": "chosen"})
	if strings.Join(got, ",") != "OTHER=keep,FOO=chosen" {
		t.Fatalf("unexpected merged env: %v", got)
	}
}

func TestEnvExecute(t *testing.T) {
	for _, tc := range []struct{ name, external, directive, want string }{
		{"skip", "external", "expose\n execute", "external"},
		{"fallback empty", "", "expose\n execute", "generated"},
		{"fallback unset", "", "expose\n execute", "generated"},
		{"always execute", "external", "execute", "generated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FOO", tc.external)
			if tc.name == "fallback unset" {
				if err := os.Unsetenv("FOO"); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(t.TempDir(), "marker")
			command := "printf generated; touch " + marker
			path := filepath.Join(t.TempDir(), "ror.kdl")
			content := "task test {\n cmd \"true\"\n env FOO=" + quoteKDL(command) + " {\n " + tc.directive + "\n }\n}\n"
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			io := rorio.NewIO()
			project := config.ParseProject(io, path)
			task, _ := project.Tasks.Get("test")
			result, err := buildTaskEnv(io, task, internal.Env{})
			if err != nil {
				t.Fatal(err)
			}
			if result[len(result)-1] != "FOO="+tc.want {
				t.Fatalf("unexpected env: %v", result)
			}
			_, err = os.Stat(marker)
			if (err == nil) == (tc.name == "skip") {
				t.Fatalf("marker status: %v", err)
			}
		})
	}
}

func quoteKDL(s string) string { return "\"" + s + "\"" }

func TestEnvExecuteErrors(t *testing.T) {
	t.Setenv("FOO", "external")
	for _, command := range []string{"", "false"} {
		io, path := envProject(t, "env FOO="+quoteKDL(command)+" {\n expose\n execute\n }")
		if command == "" {
			if err := config.ValidateProject(io, path); err == nil || !strings.Contains(err.Error(), "non-empty command") {
				t.Fatalf("validation error: %v", err)
			}
		} else {
			t.Setenv("FOO", "")
			project := config.ParseProject(io, path)
			task, _ := project.Tasks.Get("test")
			if _, err := buildTaskEnv(io, task, internal.Env{}); err == nil || !strings.Contains(err.Error(), "FOO") {
				t.Fatalf("execution error: %v", err)
			}
			if err := runTask(io, "test", project, nil, newExecutionState(), internal.Env{}); err == nil || !strings.Contains(err.Error(), "FOO") {
				t.Fatalf("task should fail on env command error: %v", err)
			}
		}
	}
}
