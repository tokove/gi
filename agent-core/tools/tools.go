// Package tools provides opt-in local tools. cwd resolves relative paths.
// It is not a sandbox. Hosts must authorize calls and isolate untrusted work.
package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

const (
	maxLines = 2000
	maxBytes = 50 * 1024
)

// Coding returns fresh tool definitions for a trusted working directory.
func Coding(cwd string) []agent.Tool {
	return []agent.Tool{Read(cwd), Bash(cwd), Edit(cwd), Write(cwd)}
}

// ReadOnly returns tools for inspecting files without executing commands.
func ReadOnly(cwd string) []agent.Tool {
	return []agent.Tool{Read(cwd), Grep(cwd), Find(cwd), LS(cwd)}
}

func local(name, description, schema string, run func(context.Context, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error)) agent.Tool {
	return agent.Tool{
		Tool: ai.Tool{Name: name, Description: description, Parameters: []byte(schema)}, Label: name,
		Execute: func(ctx context.Context, _ string, args map[string]any, update func(agent.ToolResult)) (agent.ToolResult, error) {
			if err := ctx.Err(); err != nil {
				return agent.ToolResult{}, err
			}
			return run(ctx, args, update)
		},
	}
}

func resolve(cwd string, args map[string]any) string {
	path, _ := args["path"].(string)
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[1:])
		}
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(cwd, path)
}

func number(args map[string]any, key string, fallback int) int {
	n, err := strconv.ParseFloat(fmt.Sprint(args[key]), 64)
	if err != nil {
		return fallback
	}
	return int(n)
}

func result(s string) agent.ToolResult {
	return agent.ToolResult{Content: []ai.Content{ai.TextContent{Text: s}}}
}
func failure(s string) agent.ToolResult {
	r := result(s)
	r.IsError = true
	return r
}
