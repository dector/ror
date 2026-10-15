package main

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/dector/ror/internal"
	"github.com/dector/ror/internal/io"
	taskpkg "github.com/dector/ror/internal/task"
)

type executionState struct {
	executed map[string]bool
	visiting map[string]bool
}

func newExecutionState() *executionState {
	return &executionState{
		executed: make(map[string]bool),
		visiting: make(map[string]bool),
	}
}

func runTaskWithDependencies(io io.IO, ctx internal.Context) error {
	state := newExecutionState()
	if err := runTask(io, ctx.Args.TaskName, ctx.Project, ctx.Args.TaskArgs, state, ctx.Env); err != nil {
		return err
	}

	return nil
}

func runTask(io io.IO, name string, config taskpkg.Project, args []string, state *executionState, env internal.Env) error {
	if state.visiting[name] {
		return fmt.Errorf("circular dependency detected: %s", name)
	}
	if state.executed[name] {
		return nil
	}

	state.visiting[name] = true
	defer func() { delete(state.visiting, name) }()

	task, ok := config.Tasks.Get(name)
	if !ok {
		return &taskpkg.TaskNotFoundError{Name: name}
	}

	if env.VerbosityLevel >= taskpkg.VerbosityDebug && len(task.DependsOn) > 0 {
		io.Std().Printf("[DEBUG] Task '%s' has dependencies: %v\n", name, task.DependsOn)
	}

	for _, dep := range task.DependsOn {
		if err := runTask(io, dep, config, nil, state, env); err != nil {
			return err
		}
	}

	if task.Command != "" || task.CommandTemplate != nil {
		if env.VerbosityLevel >= taskpkg.VerbosityVerbose {
			io.Std().Printf("Running task: %s\n", name)
		}

		// Determine the final command string
		var finalCommand string
		var err error

		// Vars come from global and task scope; a task's own vars override globals.
		baseVars := append(append([]taskpkg.WhereVariable{}, config.Vars...), task.Vars...)

		if task.CommandTemplate != nil {
			if env.VerbosityLevel >= taskpkg.VerbosityDebug {
				io.Std().Printf("[DEBUG] Command command before expansion: %s\n", task.CommandTemplate.Template)
				if len(task.CommandTemplate.Variables) > 0 {
					io.Std().Printf("[DEBUG] Variables to expand:\n")
					for _, v := range task.CommandTemplate.Variables {
						io.Std().Printf("[DEBUG]   - %s = %s (type: %s)\n", v.Name, v.Value, v.Type)
					}
				}
			}

			// Expand variables in template
			finalCommand, err = taskpkg.ExpandCommand(io, task.CommandTemplate, baseVars, env.VerbosityLevel)
			if err != nil {
				return fmt.Errorf("failed to expand command template for task '%s': %w", name, err)
			}

			if env.VerbosityLevel >= taskpkg.VerbosityVeryVerbose {
				io.Std().Printf("Expanded command: %s\n", finalCommand)
			}
		} else if len(baseVars) > 0 {
			// Simple command, but vars may still be referenced in it.
			template := &taskpkg.CommandTemplate{Template: task.Command}
			finalCommand, err = taskpkg.ExpandCommand(io, template, baseVars, env.VerbosityLevel)
			if err != nil {
				return fmt.Errorf("failed to expand command for task '%s': %w", name, err)
			}

			if env.VerbosityLevel >= taskpkg.VerbosityVeryVerbose {
				io.Std().Printf("Expanded command: %s\n", finalCommand)
			}
		} else {
			// Simple command
			finalCommand = task.Command
			if env.VerbosityLevel >= taskpkg.VerbosityDebug {
				io.Std().Printf("[DEBUG] Simple command (no expansion needed): %s\n", finalCommand)
			}
		}

		// Build command args array from final command and args
		commandArgs := []string{finalCommand}
		commandArgs = append(commandArgs, args...)

		fullCommand := strings.Join(commandArgs, " ")
		if env.VerbosityLevel >= taskpkg.VerbosityDebug {
			io.Std().Printf("[DEBUG] Final shell command: sh -c \"%s\"\n", fullCommand)
			if len(args) > 0 {
				io.Std().Printf("[DEBUG] Task arguments: %v\n", args)
			}
		}

		cmd := exec.Command("sh", "-c", fullCommand)
		cmd.Stdout = io.Std().Stdout()
		cmd.Stderr = io.Std().Stderr()
		cmd.Stdin = io.Std().Stdin()

		// Set environment variables from the task
		taskEnv, err := buildTaskEnv(io, task, env)
		if err != nil {
			return fmt.Errorf("failed to build environment for task '%s': %w", name, err)
		}
		if taskEnv != nil {
			cmd.Env = taskEnv
		}

		if err := io.Shell().RunCommand(cmd); err != nil {
			return fmt.Errorf("failed to run task '%s': %w", name, err)
		}
	}

	state.executed[name] = true
	return nil
}

// buildTaskEnv builds the environment variables for task execution
// by combining the current environment with task-specific variables
func buildTaskEnv(io io.IO, task taskpkg.Task, env internal.Env) ([]string, error) {
	if len(task.EnvVars) == 0 {
		return nil, nil
	}

	base := io.Shell().Environ()
	// Use the last occurrence, like os/exec, but emit only one entry per key.
	external := make(map[string]string)
	for _, entry := range base {
		if key, value, ok := strings.Cut(entry, "="); ok {
			external[key] = value
		}
	}

	keys := make([]string, 0, len(task.EnvVars))
	for key := range task.EnvVars {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	resolved := make(map[string]string, len(keys))
	for _, key := range keys {
		value := task.EnvVars[key]
		flags := task.EnvDirectives[key]
		if flags.Execute && value == "" {
			return nil, fmt.Errorf("env '%s': execute requires a non-empty command", key)
		}
		if flags.Expose && external[key] != "" {
			value = external[key]
		} else if flags.Execute {
			cmd := exec.Command("sh", "-c", value)
			cmd.Env = mergeEnv(base, resolved)
			output, err := io.Shell().ExecuteCommand(cmd)
			if err != nil {
				return nil, fmt.Errorf("failed to execute env command for '%s': %w", key, err)
			}
			value = strings.TrimSpace(string(output))
		}
		resolved[key] = value
		if env.VerbosityLevel >= taskpkg.VerbosityDebug {
			io.Std().Printf("[DEBUG]   %s=%s\n", key, value)
		}
	}
	return mergeEnv(base, resolved), nil
}

// mergeEnv replaces overridden entries rather than appending duplicate KEY= strings.
func mergeEnv(base []string, overrides map[string]string) []string {
	result := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if _, replaced := overrides[key]; ok && replaced {
			continue
		}
		result = append(result, entry)
	}
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		result = append(result, key+"="+overrides[key])
	}
	return result
}
