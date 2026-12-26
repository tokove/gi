package tools

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func TestPowerShell(t *testing.T) {
	tool := PowerShell(t.TempDir())
	got := invoke(t, tool, `{"command":"Write-Output hello; exit 7"}`, true)
	if !strings.Contains(got, "hello") || !strings.Contains(got, "code 7") {
		t.Fatal(got)
	}
	got = invoke(t, tool, `{"command":"Start-Sleep -Seconds 30","timeout":0.3}`, true)
	if !strings.Contains(got, "timed out") {
		t.Fatal(got)
	}
}

func TestPowerShellCancelTree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := `$child = Start-Process -FilePath (Get-Process -Id $PID).Path -ArgumentList '-NoProfile -Command Start-Sleep -Seconds 30' -WindowStyle Hidden -PassThru; Write-Output $child.Id; Wait-Process -Id $child.Id`
	var child *os.Process
	_, err := PowerShell(t.TempDir()).Execute(ctx, "id", map[string]any{"command": command}, func(r agent.ToolResult) {
		if child != nil {
			return
		}
		pid, err := strconv.Atoi(strings.TrimSpace(r.Content[0].(ai.TextContent).Text))
		if err != nil {
			t.Error(err)
			cancel()
			return
		}
		child, err = os.FindProcess(pid)
		if err != nil {
			t.Error(err)
		}
		cancel()
	})
	if child == nil {
		t.Fatalf("no child process: %v", err)
	}
	defer child.Release()
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { _, err := child.Wait(); exited <- err }()
	select {
	case err := <-exited:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		child.Kill()
		<-exited
		t.Fatal("shell child survived cancellation")
	}
}
