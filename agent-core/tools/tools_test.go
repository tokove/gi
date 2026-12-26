package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	var tiny bytes.Buffer
	if err := png.Encode(&tiny, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "png"), tiny.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Read(dir).Execute(context.Background(), "id", map[string]any{"path": "png"}, nil)
	if err != nil || len(r.Content) != 2 || r.Content[1].(ai.ImageContent).MIMEType != "image/png" || r.Content[1].(ai.ImageContent).Data != base64.StdEncoding.EncodeToString(tiny.Bytes()) {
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
	t.Setenv("TMPDIR", t.TempDir())
	var out shellOutput
	out.Write([]byte(strings.Repeat("x\n", maxLines+10) + "last"))
	out.close()
	if out.saveErr != nil || out.file == nil {
		t.Fatal(out.saveErr)
	}
	defer os.Remove(out.file.Name())
	if got := out.text(); !strings.HasSuffix(got, "last") || strings.Count(got, "\n") != maxLines {
		t.Fatal(len(got))
	}
}

// Only one editor can replace the original marker. Independent tools must
// re-read the file after an earlier mutation, even across different agents.
func TestConcurrentEdits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared")
	original := strings.Repeat("x", 256<<10) + "marker"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	const editors = 8
	start := make(chan struct{})
	results := make(chan bool, editors)
	for range editors {
		go func() {
			tool := Edit(dir)
			args := map[string]any{"path": "shared", "edits": []any{map[string]any{"oldText": "marker", "newText": "edited"}}}
			<-start
			r, err := tool.Execute(context.Background(), "id", args, nil)
			if err != nil {
				t.Error(err)
			}
			results <- !r.IsError
		}()
	}
	close(start)
	successes := 0
	for range editors {
		if <-results {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("%d editors replaced the same marker", successes)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != strings.Replace(original, "marker", "edited", 1) {
		t.Fatal("unexpected file contents", err)
	}
}

func TestMutationWaitCancellation(t *testing.T) {
	dir := t.TempDir()
	invoke(t, Write(dir), `{"path":"shared","content":"original"}`, false)
	path := filepath.Join(dir, "shared")
	release, err := lockFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	// An unrelated writer can proceed while the first path is held.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r, err := Write(dir).Execute(ctx, "other", map[string]any{"path": "other", "content": "ok"}, nil)
	if err != nil || r.IsError {
		t.Fatal(r, err)
	}
	for _, tc := range []struct {
		tool agent.Tool
		args map[string]any
	}{
		{Write(dir), map[string]any{"path": "shared", "content": "overwritten"}},
		{Edit(dir), map[string]any{"path": "shared", "edits": []any{map[string]any{"oldText": "original", "newText": "edited"}}}},
	} {
		wait, stop := context.WithTimeout(ctx, 25*time.Millisecond)
		_, err := tc.tool.Execute(wait, "id", tc.args, nil)
		stop()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s did not wait: %v", tc.tool.Name, err)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatalf("canceled writer modified file: %q %v", data, err)
	}
	key, err := mutationKey(path)
	if err != nil {
		t.Fatal(err)
	}
	mutationMu.Lock()
	count := len(mutations[key])
	mutationMu.Unlock()
	if count != 1 {
		t.Fatalf("got %d writers after cancellation", count)
	}
}

func TestMutationKeyThroughDirectoryLink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	before, err := mutationKey(filepath.Join(link, "new", "file"))
	if err != nil {
		t.Fatal(err)
	}
	invoke(t, Write(dir), `{"path":"new/file","content":"ok"}`, false)
	actual := filepath.Join(dir, "new", "file")
	fileLink := filepath.Join(dir, "file-link")
	if err := os.Symlink(actual, fileLink); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{actual, fileLink, filepath.Join(link, "new", "file")} {
		if after, err := mutationKey(path); err != nil || before != after {
			t.Fatalf("%q became %q: %v", before, after, err)
		}
	}
}

func TestEditArgumentCompatibility(t *testing.T) {
	dir := t.TempDir()
	invoke(t, Write(dir), `{"path":"file","content":"a"}`, false)
	for _, input := range []string{
		`{"path":"file","oldText":"a","newText":"b"}`,
		`{"path":"file","edits":{"oldText":"b","newText":"c"}}`,
		`{"path":"file","edits":"[{\"oldText\":\"c\",\"newText\":\"d\"}]"}`,
	} {
		call := ai.ToolCall{Name: "edit", ID: "edit", Arguments: []byte(input)}
		out := agent.RunToolCall(context.Background(), call, agent.RunToolCallOptions{
			Tools: []agent.Tool{Edit(dir)},
			BeforeToolCall: func(_ context.Context, c agent.ToolCallContext) (agent.BeforeToolCallResult, error) {
				if len(c.Args["edits"].([]any)) != 1 || string(c.ToolCall.Arguments) != input {
					t.Fatal(c)
				}
				return agent.BeforeToolCallResult{}, nil
			},
		})
		if out.Result.IsError {
			t.Fatal(out)
		}
	}
	if got := invoke(t, Read(dir), `{"path":"file"}`, false); got != "d" {
		t.Fatal(got)
	}
}

func TestFuzzyEdits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	original := "\ufeff untouched —  \r\n‘Ａ’ and ①  \r\nfoo   \r\nend\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	invoke(t, Edit(dir), `{"path":"file","edits":[{"oldText":"1","newText":"2"},{"oldText":"'A'","newText":"X"},{"oldText":"foo\n","newText":"bar\n"}]}`, false)
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "\ufeff untouched —  \r\nX and 2\r\nbar\r\nend\n" {
		t.Fatalf("%q %v", got, err)
	}
	for _, input := range []string{"a-b\na—b", "a–b\na—b"} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		invoke(t, Edit(dir), `{"path":"file","edits":[{"oldText":"a-b","newText":"wrong"}]}`, true)
		if got, err := os.ReadFile(path); err != nil || string(got) != input {
			t.Fatal(string(got), err)
		}
	}
}

func TestImageLimits(t *testing.T) {
	for _, tc := range []struct{ w, h, pad, wantW, wantH int }{{4000, 60, 0, 2000, 30}, {1, 4001, 0, 1, 2000}, {32, 32, imagePayload, 32, 32}} {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, tc.w, tc.h))); err != nil {
			t.Fatal(err)
		}
		buf.Write(make([]byte, tc.pad))
		r, err := readImage(context.Background(), &buf, "image/png")
		if err != nil || len(r.Content) != 2 {
			t.Fatal(r, err)
		}
		img := r.Content[1].(ai.ImageContent)
		cfg, format, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(img.Data)))
		if err != nil || cfg.Width != tc.wantW || cfg.Height != tc.wantH || "image/"+format != img.MIMEType || len(img.Data) >= imagePayload {
			t.Fatal(cfg, format, err)
		}
	}
	r, err := readImage(context.Background(), strings.NewReader("bad"), "image/png")
	if err != nil || len(r.Content) != 1 {
		t.Fatal(r, err)
	}
}

func TestShellFullOutput(t *testing.T) {
	for _, prefix := range []string{strings.Repeat("a", maxBytes), strings.Repeat("a\n", maxLines)} {
		var out shellOutput
		out.Write([]byte(prefix))
		if out.file != nil {
			t.Fatal("saved output at exact limit")
		}
		out.Write([]byte("end"))
		out.Write([]byte("!"))
		out.close()
		if out.saveErr != nil || out.file == nil {
			t.Fatal(out.saveErr)
		}
		path := out.file.Name()
		defer os.Remove(path)
		got, err := os.ReadFile(path)
		if err != nil || string(got) != prefix+"end!" || !strings.Contains(out.text(), path) {
			t.Fatal("incomplete output", err)
		}
	}
}

func TestShellTruncatedResult(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	dir := t.TempDir()
	cmd := map[string]any{"command": "printf '%060000d' 1; exit 7"}
	r, err := Bash(dir).Execute(context.Background(), "id", cmd, nil)
	if err != nil || !r.IsError {
		t.Fatal(err)
	}
	details, ok := r.Details.(ShellDetails)
	if !ok || details.FullOutputPath == "" {
		t.Fatal(details)
	}
	defer os.Remove(details.FullOutputPath)
	data, err := os.ReadFile(details.FullOutputPath)
	if err != nil || !bytes.HasSuffix(data, []byte(strings.Repeat("0", 59999)+"1")) || !strings.Contains(r.Content[0].(ai.TextContent).Text, details.FullOutputPath) {
		t.Fatal(len(data), err)
	}
}

func TestShellSaveFailure(t *testing.T) {
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, filepath.Join(t.TempDir(), "missing"))
	}
	var out shellOutput
	out.Write(bytes.Repeat([]byte("x"), maxBytes+1))
	out.close()
	if out.saveErr == nil || !strings.Contains(out.text(), "Could not save") || !strings.HasSuffix(out.text(), "xxx") {
		t.Fatal("expected unsaved tail")
	}
}
