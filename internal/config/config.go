package config

import (
	"fmt"

	"github.com/dector/kdly"
	"github.com/dector/ror/internal/io"
	"github.com/dector/ror/internal/task"
	orderedmap "github.com/wk8/go-ordered-map/v2"
)

var compatibilityTaskfile = true

func ParseProject(io io.IO, filename string) task.Project {
	doc, err := readProject(io, filename)
	if err != nil {
		panic(err)
	}

	config := task.Project{
		Tasks: orderedmap.New[string, task.Task](),
	}

	// Iterate over top-level nodes
	for _, node := range doc.Nodes {
		if node.Name == "default" {
			// Parse default node with properties: task and args
			for _, prop := range node.Properties {
				if prop.Key == "task" {
					config.DefaultTask = prop.Value.Value
				} else if prop.Key == "args" {
					// Split args by whitespace to get individual arguments
					argsStr := prop.Value.Value
					if argsStr != "" {
						// Simple split by space - could be enhanced to handle quoted strings
						config.DefaultArgs = splitArgs(argsStr)
					}
				}
			}

			if config.DefaultTask == "" {
				panic("default node requires a 'task' property")
			}
		} else if node.Name == "vars" {
			config.Vars = parseVarsBlock(node)
		} else if node.Name == "use" {
			if len(node.Arguments) != 1 || len(node.Properties) != 0 {
				panic("use requires one plugin name and no properties")
			}
			switch name := node.Arguments[0].Value; name {
			case "dotenv":
				if config.DotenvFiles != nil {
					panic("duplicate plugin: dotenv")
				}
				config.DotenvFiles = parseDotenvFiles(node)
			default:
				panic(fmt.Sprintf("unknown plugin: %s", name))
			}
		} else {
			// fmt.Printf("[DEBUG] Found task node: %+v\n", node.Name)
			// fmt.Printf("[DEBUG] Found task node: %+v\n", node)
			// fmt.Printf("[DEBUG] Arguments: %+v\n", node.Arguments)
			// fmt.Printf("[DEBUG] Children: %+v\n", node.Children)

			if node.Name != "task" {
				panic(fmt.Sprintf("unknown top-level node: %s", node.Name))
			}

			if len(node.Arguments) < 1 {
				panic("task node requires a name argument")
			}

			taskName := node.Arguments[0].Value

			parsedTask := task.Task{
				Name:          taskName,
				DependsOn:     []string{},
				EnvVars:       make(map[string]string),
				EnvDirectives: make(map[string]task.EnvDirective),
			}

			if node.Children != nil {
				for _, child := range node.Children {
					switch child.Name {
					case "cmd":
						cmd, cmdTemplate := parseCmdNode(child)
						if cmdTemplate != nil {
							parsedTask.CommandTemplate = cmdTemplate
						} else {
							parsedTask.Command = cmd
						}
					case "description":
						if len(child.Arguments) > 0 {
							parsedTask.Description = child.Arguments[0].Value
						}
					case "vars":
						parsedTask.Vars = parseVarsBlock(child)
					case "depends":
						if child.Children != nil {
							for _, dep := range child.Children {
								if dep.Name == "on" && len(dep.Arguments) > 0 {
									parsedTask.DependsOn = append(parsedTask.DependsOn, dep.Arguments[0].Value)
								}
							}
						}
					case "env":
						// env KEY="value" (property syntax)
						flags := task.EnvDirective{}
						for _, directive := range child.Children {
							if len(directive.Arguments) != 0 || len(directive.Properties) != 0 || len(directive.Children) != 0 {
								panic(fmt.Sprintf("env directive '%s' must not have arguments or children", directive.Name))
							}
							switch directive.Name {
							case "expose":
								flags.Expose = true
							case "execute":
								flags.Execute = true
							default:
								panic(fmt.Sprintf("unknown env directive: %s", directive.Name))
							}
						}
						for _, prop := range child.Properties {
							if flags.Execute && prop.Value.Value == "" {
								panic(fmt.Sprintf("env '%s': execute requires a non-empty command", prop.Key))
							}
							parsedTask.EnvVars[prop.Key] = prop.Value.Value
							parsedTask.EnvDirectives[prop.Key] = flags
						}
					default:
						panic(fmt.Sprintf("unknown property in task '%s': %s", taskName, child.Name))
					}
				}
			}

			config.Tasks.Set(taskName, parsedTask)
		}
	}

	// Expand descriptions and env values now that all global and task vars are
	// known. Vars are static strings, so this needs no shell execution.
	for pair := config.Tasks.Oldest(); pair != nil; pair = pair.Next() {
		parsedTask := pair.Value
		vars := append(append([]task.WhereVariable{}, config.Vars...), parsedTask.Vars...)
		scope := task.VarsScope(vars)

		parsedTask.Description = task.Substitute(parsedTask.Description, scope)
		for key, value := range parsedTask.EnvVars {
			parsedTask.EnvVars[key] = task.Substitute(value, scope)
		}

		config.Tasks.Set(pair.Key, parsedTask)
	}

	return config
}

// ValidateProject parses filename and reports whether it is a valid ror
// configuration. It does not run any commands or dependencies. Parse errors and
// semantic errors (which ParseProject reports via panic) are returned as error.
func ValidateProject(io io.IO, filename string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
				return
			}
			err = fmt.Errorf("%v", r)
		}
	}()

	_ = ParseProject(io, filename)
	return nil
}

func parseDotenvFiles(node kdly.Node) []string {
	if len(node.Children) == 0 {
		return []string{".env", ".env.local"}
	}
	if len(node.Children) != 1 || node.Children[0].Name != "files" {
		panic("use dotenv accepts only a single files node")
	}
	files := node.Children[0]
	if len(files.Arguments) == 0 || len(files.Properties) != 0 || len(files.Children) != 0 {
		panic("dotenv files requires one or more paths and no properties or children")
	}
	paths := make([]string, 0, len(files.Arguments))
	for _, arg := range files.Arguments {
		if arg.Value == "" {
			panic("dotenv file path must not be empty")
		}
		paths = append(paths, arg.Value)
	}
	return paths
}

func readProject(io io.IO, filename string) (*kdly.Document, error) {
	content, err := io.Files().ReadFile(filename)
	if err != nil {
		return nil, err
	}

	return kdly.Parse(string(content))
}

func CheckTaskfileExists(io io.IO) bool {
	if !compatibilityTaskfile {
		return false
	}

	_, err := io.Files().Stat("Taskfile.yml")
	return err == nil
}

// parseVarsBlock parses a 'vars' block into a list of static variables.
// Each child is a variable: the node name is the variable name and the single
// argument is its value, e.g. `hostname "hello"`.
func parseVarsBlock(node kdly.Node) []task.WhereVariable {
	if len(node.Arguments) > 0 || len(node.Properties) > 0 {
		panic("vars block must not have arguments or properties")
	}

	vars := make([]task.WhereVariable, 0, len(node.Children))
	seen := make(map[string]bool, len(node.Children))
	for _, child := range node.Children {
		if len(child.Properties) > 0 || len(child.Children) > 0 {
			panic(fmt.Sprintf("vars entry '%s' must be a name and a single value", child.Name))
		}
		if len(child.Arguments) != 1 {
			panic(fmt.Sprintf("vars entry '%s' requires exactly one value", child.Name))
		}
		if seen[child.Name] {
			panic(fmt.Sprintf("duplicate vars entry: %s", child.Name))
		}
		seen[child.Name] = true

		vars = append(vars, task.WhereVariable{
			Name:  child.Name,
			Value: child.Arguments[0].Value,
			Type:  task.WhereTypeStr,
		})
	}

	return vars
}

// parseCmdNode parses a cmd node and returns either a simple command or a CommandTemplate
func parseCmdNode(node kdly.Node) (string, *task.CommandTemplate) {
	if len(node.Arguments) == 0 {
		panic("cmd node requires a command string")
	}

	cmdString := node.Arguments[0].Value

	// Check if there are where blocks (children)
	if len(node.Children) == 0 {
		// Simple command without where blocks
		return cmdString, nil
	}

	// Parse where blocks
	variables := parseWhereBlocks(node.Children)

	return "", &task.CommandTemplate{
		Template:  cmdString,
		Variables: variables,
	}
}

// parseWhereBlocks recursively parses where blocks
func parseWhereBlocks(nodes []kdly.Node) []task.WhereVariable {
	var variables []task.WhereVariable

	for _, node := range nodes {
		if node.Name != "where" {
			panic(fmt.Sprintf("unexpected child in cmd block: %s (expected 'where')", node.Name))
		}

		variable := parseWhereVariable(node)
		variables = append(variables, variable)
	}

	return variables
}

// parseWhereVariable parses a single where variable
func parseWhereVariable(node kdly.Node) task.WhereVariable {
	if len(node.Properties) == 0 {
		panic("where node requires at least one property (the variable definition)")
	}

	// Find the main variable property (the one that's not 'as')
	var varName string
	var varValue string
	found := false

	for _, prop := range node.Properties {
		if prop.Key != "as" {
			varName = prop.Key
			varValue = prop.Value.Value
			found = true
			break
		}
	}

	if !found {
		panic("where node missing variable property (only found 'as')")
	}

	// Check for 'execute' child node to determine type
	varType := task.WhereTypeStr // default
	var children []task.WhereVariable

	if len(node.Children) > 0 {
		// Check if first child is 'execute' node
		if len(node.Children) == 1 && node.Children[0].Name == "execute" {
			varType = task.WhereTypeCmd
		} else {
			// Parse nested where blocks recursively
			children = parseWhereBlocks(node.Children)
		}
	}

	return task.WhereVariable{
		Name:     varName,
		Value:    varValue,
		Type:     varType,
		Children: children,
	}
}

// splitArgs splits a string of arguments by whitespace
// This is a simple implementation that doesn't handle quoted strings
func splitArgs(argsStr string) []string {
	if argsStr == "" {
		return nil
	}

	var args []string
	var current string
	inQuote := false
	quoteChar := rune(0)

	for _, ch := range argsStr {
		if !inQuote {
			if ch == ' ' || ch == '\t' {
				if current != "" {
					args = append(args, current)
					current = ""
				}
				continue
			} else if ch == '"' || ch == '\'' {
				inQuote = true
				quoteChar = ch
				continue
			}
		} else {
			if ch == quoteChar {
				inQuote = false
				quoteChar = 0
				continue
			}
		}

		current += string(ch)
	}

	if current != "" {
		args = append(args, current)
	}

	return args
}
