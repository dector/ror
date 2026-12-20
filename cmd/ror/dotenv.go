package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/dector/ror/internal/io"
	"github.com/joho/godotenv"
)

func withDotenv(base io.IO, projectFile string, paths []string) (io.IO, error) {
	values := make(map[string]string)
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(projectFile), path)
		}
		data, err := base.Files().ReadFile(path)
		if base.Files().IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load dotenv file: %w", err)
		}
		entries, err := godotenv.UnmarshalBytes(data)
		if err != nil {
			// The parser error can include the original file contents.
			return nil, fmt.Errorf("invalid dotenv file %q", path)
		}
		for key, value := range entries {
			if key == "" || strings.IndexFunc(key, unicode.IsSpace) >= 0 || strings.ContainsRune(value, 0) {
				return nil, fmt.Errorf("invalid dotenv file %q", path)
			}
			values[key] = value
		}
	}

	shell := base.Shell()
	exported := shell.Environ()
	for _, entry := range exported {
		if key, _, ok := strings.Cut(entry, "="); ok {
			delete(values, key)
		}
	}
	if len(values) == 0 {
		return base, nil
	}
	return dotenvIO{IO: base, shell: dotenvShell{Shell: shell, env: mergeEnv(exported, values)}}, nil
}

type dotenvIO struct {
	io.IO
	shell dotenvShell
}

func (d dotenvIO) Shell() io.Shell { return d.shell }

// The merged environment is the default even for expansion commands that don't
// set Cmd.Env. Commands with task overrides already use Environ as their base.
type dotenvShell struct {
	io.Shell
	env []string
}

func (s dotenvShell) Environ() []string { return s.env }

func (s dotenvShell) ExecuteCommand(cmd *exec.Cmd) ([]byte, error) {
	if cmd.Env == nil {
		cmd.Env = s.env
	}
	return s.Shell.ExecuteCommand(cmd)
}

func (s dotenvShell) RunCommand(cmd *exec.Cmd) error {
	if cmd.Env == nil {
		cmd.Env = s.env
	}
	return s.Shell.RunCommand(cmd)
}
