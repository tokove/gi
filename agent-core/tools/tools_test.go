package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func invoke(t *testing.T, tool agent.Tool, input string, wantError bool) string {
	t.Helper()
	args, err := ai.ValidateToolArguments(tool.Tool, ai.ToolCall{Name: tool.Name, Arguments: json.RawMessage(input)})
	if err != nil {
		t.Fatal(err)
	}
	r, err := tool.Execute(context.Background(), "call", args, nil)
	if err != nil || r.IsError != wantError {
		t.Fatalf("%s: %+v %v", tool.Name, r, err)
	}
	return r.Content[0].(ai.TextContent).Text
}

func TestGroups(t *testing.T) {
	for want, group := range map[string][]agent.Tool{"read bash edit write": Coding("."), "read grep find ls": ReadOnly(".")} {
		var names []string
		for _, tool := range group {
			names = append(names, tool.Name)
		}
		if strings.Join(names, " ") != want {
			t.Fatal(names)
		}
	}
	for _, tool := range append(append(Coding("."), ReadOnly(".")...), PowerShell(".")) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := tool.Execute(ctx, "id", nil, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: %v", tool.Name, err)
		}
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	invoke(t, Write(dir), `{"path":"sub/file","content":"\ufeffone\r\ntwo\r\nthree\r\none"}`, false)
	for _, edits := range []string{
		`[{"oldText":"one","newText":"x"}]`,
		`[{"oldText":"two","newText":"x"},{"oldText":"missing","newText":"y"}]`,
		`[{"oldText":"two","newText":"x"},{"oldText":"wo","newText":"y"}]`,
	} {
		invoke(t, Edit(dir), `{"path":"sub/file","edits":`+edits+"}", true)
	}
	check := func(want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "sub/file"))
		if err != nil || string(data) != want {
			t.Fatalf("%q: %v", data, err)
		}
	}
	check("\uFEFFone\r\ntwo\r\nthree\r\none")
	invoke(t, Edit(dir), `{"path":"sub/file","edits":[{"oldText":"three","newText":"two"},{"oldText":"one\ntwo","newText":"X\nY"}]}`, false)
	check("\uFEFFX\r\nY\r\ntwo\r\none")
	got := invoke(t, Read(dir), `{"path":"sub/file","offset":2,"limit":2}`, false)
	if !strings.HasPrefix(got, "Y\ntwo\n") || !strings.Contains(got, "offset=4") {
		t.Fatal(got)
	}
	invoke(t, Read(dir), `{"path":"sub/file","offset":5}`, true)
}

func TestReadLongLineAndImage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "text"), []byte(strings.Repeat("a", maxBytes+1)+"\nend"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := invoke(t, Read(dir), `{"path":"text"}`, false); !strings.Contains(got, "exceeds") {
		t.Fatal(len(got))
	}
	if got := invoke(t, Read(dir), `{"path":"text","offset":2}`, false); got != "end" {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(dir, "png"), []byte("\x89PNG\r\n\x1a\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Read(dir).Execute(context.Background(), "id", map[string]any{"path": "png"}, nil)
	if err != nil || len(r.Content) != 2 || r.Content[1].(ai.ImageContent).MIMEType != "image/png" {
		t.Fatal(r, err)
	}
}

func TestSearch(t *testing.T) {
	dir := t.TempDir()
	for path, content := range map[string]string{
		".gitignore": "*.go\n!a.go\nvendor/\n", "vendor/a.go": "skip", "src/a.go": "before\nA.b\nafter\n",
		"src/b.go": "skip", "src/a.txt": "a.b", "src/gen/a.go": "skip", "src/.ignore": "/gen/\n",
	} {
		data, _ := json.Marshal(map[string]string{"path": path, "content": content})
		invoke(t, Write(dir), string(data), false)
	}
	if got := invoke(t, LS(dir), `{}`, false); got != ".gitignore\nsrc/\nvendor/" {
		t.Fatal(got)
	}
	for _, pattern := range []string{"*.go", "src/**/*.go"} {
		if got := invoke(t, Find(dir), `{"pattern":"`+pattern+`"}`, false); got != "src/a.go" {
			t.Fatal(got)
		}
	}
	got := invoke(t, Grep(dir), `{"pattern":"a.b","glob":"*.go","literal":true,"ignoreCase":true,"context":1}`, false)
	if got != "src/a.go-1- before\nsrc/a.go:2: A.b\nsrc/a.go-3- after" {
		t.Fatal(got)
	}
	invoke(t, Grep(dir), `{"pattern":"("}`, true)
}

func TestBash(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	tool := Bash(t.TempDir())
	if got := invoke(t, tool, `{"command":"printf out; printf err >&2; exit 3"}`, true); !strings.Contains(got, "outerr") || !strings.Contains(got, "code 3") {
		t.Fatal(got)
	}
	if got := invoke(t, tool, `{"command":"sleep 5","timeout":0.05}`, true); !strings.Contains(got, "timed out") {
		t.Fatal(got)
	}
	var out shellOutput
	out.Write([]byte(strings.Repeat("x\n", maxLines+10) + "last"))
	if got := out.text(); !strings.HasSuffix(got, "last") || strings.Count(got, "\n") != maxLines {
		t.Fatal(len(got))
	}
}
