package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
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
	tool := local(name, "Execute a "+name+" command. Optional timeout in seconds. Returns the last 2000 lines or 50 KiB of combined output and a temporary file path when truncated.", `{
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
			out.close()
			parentErr := parent.Err()
			if out.file != nil && (parentErr != nil || out.saveErr != nil) {
				os.Remove(out.file.Name())
			}
			if parentErr != nil {
				return agent.ToolResult{}, parentErr
			}
			text := out.text()
			finish := func(text string, failed bool) agent.ToolResult {
				r := result(text)
				r.IsError = failed
				if out.saveErr != nil {
					r.Details = ShellDetails{FullOutputError: "Could not save full output."}
				} else if out.file != nil {
					r.Details = ShellDetails{FullOutputPath: out.file.Name()}
				}
				return r
			}
			if ctx.Err() != nil {
				return finish(text+"\nCommand timed out.", true), nil
			}
			if err != nil {
				var status *exec.ExitError
				if errors.As(err, &status) {
					return finish(fmt.Sprintf("%s\nCommand exited with code %d.", text, status.ExitCode()), true), nil
				}
				return finish(text+"Could not run "+name+" command.", true), nil
			}
			if text == "" {
				text = "(no output)"
			}
			return finish(text, false), nil
		})
	tool.ExecutionMode = agent.ToolSequential
	return tool
}

// ShellDetails describes truncated command output. The host owns the
// temporary file and should remove it as soon as it is no longer needed.
type ShellDetails struct {
	FullOutputPath  string
	FullOutputError string
}

// os/exec serializes writes when stdout and stderr share a writer.
type shellOutput struct {
	tail      []byte
	truncated bool
	file      *os.File
	saveErr   error
	newlines  int
	update    func(agent.ToolResult)
	last      time.Time
}

func (out *shellOutput) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if !out.truncated {
		out.newlines += bytes.Count(p, []byte{'\n'})
		if len(out.tail)+len(p) > maxBytes || out.newlines > maxLines || out.newlines == maxLines && p[len(p)-1] != '\n' {
			out.truncated = true
			out.file, out.saveErr = os.CreateTemp("", "gi-shell-*.log")
			if out.saveErr == nil {
				_, out.saveErr = out.file.Write(out.tail)
			}
		}
	}
	if out.file != nil && out.saveErr == nil {
		_, out.saveErr = out.file.Write(p)
	}
	out.tail = append(out.tail, p...)
	if len(out.tail) > maxBytes {
		out.tail = out.tail[len(out.tail)-maxBytes:]
	}
	if out.update != nil && time.Since(out.last) >= 100*time.Millisecond {
		out.last = time.Now()
		out.update(result(out.text()))
	}
	return len(p), nil
}

func (out *shellOutput) close() {
	if out.file != nil {
		if err := out.file.Close(); err != nil && out.saveErr == nil {
			out.saveErr = err
		}
	}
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
		if out.saveErr != nil {
			return "[Earlier output truncated. Could not save full output.]\n" + text
		}
		return "[Earlier output truncated. Full output: " + out.file.Name() + "]\n" + text
	}
	return text
}
