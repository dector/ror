package task

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/dector/ror/internal/io"
)

var VariableRegexp = regexp.MustCompile(`%%([a-zA-Z0-9_-]+)%%`)

// ExpandCommand expands a CommandTemplate by resolving all variables.
// baseVars are resolved first (lowest precedence), so global and task-level
// vars can be overridden by the template's own where blocks.
func ExpandCommand(io io.IO, template *CommandTemplate, baseVars []WhereVariable, verbosityLevel int) (string, error) {
	if template == nil {
		return "", fmt.Errorf("nil command template")
	}

	// Build variable scope by processing where blocks bottom-up
	scope, err := baseScope(io, baseVars, verbosityLevel)
	if err != nil {
		return "", err
	}

	for _, variable := range template.Variables {
		if err := expandVariable(io, variable, scope, verbosityLevel); err != nil {
			return "", err
		}
	}

	if verbosityLevel >= VerbosityDebug {
		io.Std().Printf("[DEBUG] Variable expansion complete. Scope:\n")
		for k, v := range scope {
			io.Std().Printf("[DEBUG]   %%%s%% = %s\n", k, v)
		}
	}

	// Substitute variables in the template
	result := substituteVariables(io, template.Template, scope, verbosityLevel)

	if verbosityLevel >= VerbosityDebug {
		io.Std().Printf("[DEBUG] After variable substitution: %s\n", result)
	}

	return result, nil
}

// baseScope resolves base vars into a name->value scope. Later vars override
// earlier ones, so callers pass global vars first and task vars after.
func baseScope(io io.IO, baseVars []WhereVariable, verbosityLevel int) (map[string]string, error) {
	scope := make(map[string]string)
	for _, variable := range baseVars {
		if err := expandVariable(io, variable, scope, verbosityLevel); err != nil {
			return nil, err
		}
	}
	return scope, nil
}

// VarsScope builds a flat name->value scope from vars. Later entries win.
// It is meant for static vars, which never run shell commands.
func VarsScope(vars []WhereVariable) map[string]string {
	scope := make(map[string]string, len(vars))
	for _, v := range vars {
		scope[v.Name] = v.Value
	}
	return scope
}

// Substitute replaces %%name%% in text using scope and leaves unknown names
// as-is. Unlike the cmd expansion it never reports warnings; it is meant for
// static text such as descriptions and env values.
func Substitute(text string, scope map[string]string) string {
	return VariableRegexp.ReplaceAllStringFunc(text, func(match string) string {
		if value, ok := scope[match[2:len(match)-2]]; ok {
			return value
		}
		return match
	})
}

// expandVariable recursively expands a variable and adds it to scope
func expandVariable(io io.IO, variable WhereVariable, scope map[string]string, verbosityLevel int) error {
	if verbosityLevel >= VerbosityDebug {
		io.Std().Printf("[DEBUG] Expanding variable: %s (initial value: %s, type: %s)\n", variable.Name, variable.Value, variable.Type)
	}

	// First, expand all children (bottom-up)
	childScope := make(map[string]string)
	for _, child := range variable.Children {
		if err := expandVariable(io, child, childScope, verbosityLevel); err != nil {
			return err
		}
	}

	// Substitute child variables in this variable's value
	value := substituteVariables(io, variable.Value, childScope, verbosityLevel)

	if verbosityLevel >= VerbosityDebug && len(childScope) > 0 {
		io.Std().Printf("[DEBUG] Variable '%s' after child substitution: %s\n", variable.Name, value)
	}

	// If type is cmd, execute it
	if variable.Type == WhereTypeCmd {
		if verbosityLevel >= VerbosityDebug {
			io.Std().Printf("[DEBUG] Executing command for variable '%s': %s\n", variable.Name, value)
		}
		output, err := executeCommand(io, value)
		if err != nil {
			return fmt.Errorf("failed to execute command for variable '%s': %w", variable.Name, err)
		}
		value = strings.TrimSpace(output)
		if verbosityLevel >= VerbosityDebug {
			io.Std().Printf("[DEBUG] Command output for '%s': %s\n", variable.Name, value)
		}
	}

	// Check for undefined variables in the expanded value
	undefinedVars := findUndefinedVariables(value)
	for _, undefinedVar := range undefinedVars {
		fmt.Fprintf(io.Std().Stderr(), "Warning: undefined variable '%%%s%%' in variable '%s'\n", undefinedVar, variable.Name)
	}

	// Add to scope
	scope[variable.Name] = value

	if verbosityLevel >= VerbosityDebug {
		io.Std().Printf("[DEBUG] Variable '%s' final value: %s\n", variable.Name, value)
	}

	return nil
}

// executeCommand executes a shell command and returns stdout
func executeCommand(io io.IO, command string) (string, error) {
	cmd := exec.Command("sh", "-c", command)
	output, err := io.Shell().ExecuteCommand(cmd)
	if err != nil {
		return "", err
	}
	return string(output), nil
}

// substituteVariables replaces %%variable%% placeholders in text
func substituteVariables(io io.IO, text string, scope map[string]string, verbosityLevel int) string {
	// Regex to find %%variable%% patterns
	re := regexp.MustCompile(`%%([a-zA-Z0-9_-]+)%%`)

	result := re.ReplaceAllStringFunc(text, func(match string) string {
		// Extract variable name (remove %% markers)
		varName := match[2 : len(match)-2]

		// Look up in scope
		if value, ok := scope[varName]; ok {
			if verbosityLevel >= VerbosityDebug {
				io.Std().Printf("[DEBUG] Substituting %%%s%% with: %s\n", varName, value)
			}
			return value
		}

		// Variable not defined - warn and leave as-is
		fmt.Fprintf(io.Std().Stderr(), "Warning: undefined variable '%%%s%%', leaving as-is\n", varName)
		return match
	})

	return result
}

// findUndefinedVariables finds all %%variable%% patterns in text
func findUndefinedVariables(text string) []string {
	matches := VariableRegexp.FindAllStringSubmatch(text, -1)

	var variables []string
	for _, match := range matches {
		if len(match) > 1 {
			variables = append(variables, match[1])
		}
	}

	return variables
}
