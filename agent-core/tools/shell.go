package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/tokove/gi/agent-core"
)

// Bash runs commands with the host's privileges and environment.
// Use only in trusted or externally isolated environments.
func Bash(cwd string) agent.Tool { return shell(cwd, "bash") }

// PowerShell uses pwsh or Windows PowerShell with the same permissions as Bash.
func PowerShell(cwd string) agent.Tool { return shell(cwd, "powershell") }

func shell(cwd, name string) agent.Tool {
	tool := local(name, "Execute a "+name+" command. Optional timeout in seconds. Returns the last 2000 lines or 50 KiB of combined output.", `{
		"type":"object","required":["command"],"properties":{"command":{"type":"string","minLength":1},
		"timeout":{"type":"number","exclusiveMinimum":0,"maximum":9223372036}}}`,
		func(parent context.Context, args map[string]any, update func(agent.ToolResult)) (agent.ToolResult, error) {
			ctx := parent
			if timeout, ok := args["timeout"]; ok {
				var seconds float64
				if _, err := fmt.Sscan(fmt.Sprint(timeout), &seconds); err != nil {
					return agent.ToolResult{}, err
				}
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(parent, time.Duration(seconds*float64(time.Second)))
				defer cancel()
			}
			command := args["command"].(string)
			var cmd *exec.Cmd
			if name == "bash" {
				cmd = exec.CommandContext(ctx, "bash", "-c", command)
			} else {
				bin := "pwsh"
				if _, err := exec.LookPath(bin); err != nil {
					bin = "powershell"
				}
				cmd = exec.CommandContext(ctx, bin, "-NoProfile", "-NonInteractive", "-Command", command)
			}
			cmd.Dir = cwd
			cmd.WaitDelay = time.Second
			configureCancellation(cmd)
			out := &shellOutput{update: update}
			cmd.Stdout, cmd.Stderr = out, out
			err := cmd.Run()
			if parent.Err() != nil {
				return agent.ToolResult{}, parent.Err()
			}
			text := out.text()
			if ctx.Err() != nil {
				return failure(text + "\nCommand timed out."), nil
			}
			if err != nil {
				var status *exec.ExitError
				if errors.As(err, &status) {
					return failure(fmt.Sprintf("%s\nCommand exited with code %d.", text, status.ExitCode())), nil
				}
				return failure("Could not run " + name + " command."), nil
			}
			if text == "" {
				text = "(no output)"
			}
			return result(text), nil
		})
	tool.ExecutionMode = agent.ToolSequential
	return tool
}

// os/exec serializes writes when stdout and stderr share a writer.
type shellOutput struct {
	tail      []byte
	truncated bool
	update    func(agent.ToolResult)
	last      time.Time
}

func (out *shellOutput) Write(p []byte) (int, error) {
	out.tail = append(out.tail, p...)
	if len(out.tail) > maxBytes {
		out.truncated = true
		out.tail = out.tail[len(out.tail)-maxBytes:]
	}
	if out.update != nil && time.Since(out.last) >= 100*time.Millisecond {
		out.last = time.Now()
		out.update(result(out.text()))
	}
	return len(p), nil
}

func (out *shellOutput) text() string {
	data := out.tail
	extra := bytes.Count(data, []byte{'\n'}) + 1 - maxLines
	if bytes.HasSuffix(data, []byte{'\n'}) {
		extra--
	}
	truncated := out.truncated || extra > 0
	for ; extra > 0; extra-- {
		data = data[bytes.IndexByte(data, '\n')+1:]
	}
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	if truncated {
		return "[Earlier output truncated]\n" + text
	}
	return text
}
