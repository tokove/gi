package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

// Read reads text by 1-based line number or returns an image attachment.
func Read(cwd string) agent.Tool {
	return local("read", "Read text or an image. Text starts at offset (1-based) and is limited to 2000 lines or 50 KiB.", `{
		"type":"object","required":["path"],"properties":{
		"path":{"type":"string","minLength":1},
		"offset":{"type":"integer","minimum":1,"maximum":2147483647},
		"limit":{"type":"integer","minimum":1,"maximum":2147483647}}}`,
		func(ctx context.Context, args map[string]any, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			path := resolve(cwd, args)
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				return failure("Expected a regular file."), nil
			}
			file, err := os.Open(path)
			if err != nil {
				return failure("Cannot open file."), nil
			}
			defer file.Close()
			reader := bufio.NewReader(file)
			head, _ := reader.Peek(512)
			mime := http.DetectContentType(head)
			switch mime {
			case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
				data, err := io.ReadAll(reader)
				if err != nil {
					return agent.ToolResult{}, err
				}
				r := result("Read image file [" + mime + "]")
				r.Content = append(r.Content, ai.ImageContent{MIMEType: mime, Data: base64.StdEncoding.EncodeToString(data)})
				return r, ctx.Err()
			}
			offset, limit := number(args, "offset", 1), min(maxLines, number(args, "limit", maxLines))
			var out strings.Builder
			for n := 1; ; n++ {
				if err := ctx.Err(); err != nil {
					return agent.ToolResult{}, err
				}
				line, err := reader.ReadSlice('\n')
				if err == bufio.ErrBufferFull {
					data := bytes.Clone(line)
					for err == bufio.ErrBufferFull {
						if ctx.Err() != nil {
							return agent.ToolResult{}, ctx.Err()
						}
						line, err = reader.ReadSlice('\n')
						if len(data) <= maxBytes {
							data = append(data, line...)
						}
					}
					line = data
				}
				if err != nil && err != io.EOF {
					return failure("Cannot read file."), nil
				}
				if n >= offset {
					line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
					if n-offset >= limit || out.Len()+len(line)+min(1, n-offset) > maxBytes {
						if n == offset {
							return result(fmt.Sprintf("[Line %d exceeds 50 KiB.]", n)), nil
						}
						fmt.Fprintf(&out, "\n\n[Use offset=%d to continue.]", n)
						break
					}
					if n > offset {
						out.WriteByte('\n')
					}
					out.Write(line)
				}
				if err == io.EOF {
					if n < offset {
						return failure("Offset is beyond end of file."), nil
					}
					break
				}
			}
			return result(strings.ToValidUTF8(out.String(), "\uFFFD")), nil
		})
}

// Write creates parent directories and overwrites the requested file.
// Write and Edit serialize changes to the same path across agents in this process.
// A canceled waiter leaves the queue without touching the file.
func Write(cwd string) agent.Tool {
	tool := local("write", "Create or overwrite a file, creating missing directories.", `{
		"type":"object","required":["path","content"],"properties":{
		"path":{"type":"string","minLength":1},"content":{"type":"string"}}}`,
		func(ctx context.Context, args map[string]any, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			path := resolve(cwd, args)
			release, err := lockFile(ctx, path)
			if err != nil {
				return agent.ToolResult{}, err
			}
			defer release()
			data := []byte(args["content"].(string))
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				return failure("Cannot create parent directory."), nil
			}
			if err := ctx.Err(); err != nil {
				return agent.ToolResult{}, err
			}
			if err := os.WriteFile(path, data, 0644); err != nil {
				return failure("Cannot write file."), nil
			}
			return result(fmt.Sprintf("Successfully wrote %d bytes.", len(data))), nil
		})
	tool.ExecutionMode = agent.ToolSequential
	return tool
}

// Normalize alternate edit shapes before validation and authorization.
func prepareEditArguments(args map[string]any) (map[string]any, error) {
	value := args["edits"]
	if raw, ok := value.(string); ok {
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return nil, err
		}
		args["edits"] = value
	}
	if single, ok := value.(map[string]any); ok {
		args["edits"] = []any{single}
	}
	old, hasOld := args["oldText"].(string)
	replacement, hasNew := args["newText"].(string)
	if hasOld && hasNew {
		edits, ok := args["edits"].([]any)
		if args["edits"] != nil && !ok {
			return args, nil
		}
		args["edits"] = append(edits, map[string]any{"oldText": old, "newText": replacement})
		delete(args, "oldText")
		delete(args, "newText")
	}
	return args, nil
}

// Edit holds the same per-path lock as Write while reading, validating all
// replacements against the original file, and writing the result.
func Edit(cwd string) agent.Tool {
	tool := local("edit", "Replace unique, non-overlapping occurrences of oldText in the original file with newText.", `{
		"type":"object","required":["path","edits"],"properties":{
		"path":{"type":"string","minLength":1},"edits":{"type":"array","minItems":1,
		"items":{"type":"object","required":["oldText","newText"],"properties":{
		"oldText":{"type":"string","minLength":1},"newText":{"type":"string"}}}}}}`,
		func(ctx context.Context, args map[string]any, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			path := resolve(cwd, args)
			release, err := lockFile(ctx, path)
			if err != nil {
				return agent.ToolResult{}, err
			}
			defer release()
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				return failure("Expected a regular file."), nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return failure("Cannot read file to edit."), nil
			}
			source := strings.TrimPrefix(string(data), "\uFEFF")
			normalize := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
			original := normalize(source)
			edits := args["edits"].([]any)
			folded := foldEditText(original)
			base := original
			for _, item := range edits {
				old := normalize(item.(map[string]any)["oldText"].(string))
				if !strings.Contains(original, old) {
					base = folded
					break
				}
			}
			var changes []editChange
			for _, item := range edits {
				if err := ctx.Err(); err != nil {
					return agent.ToolResult{}, err
				}
				edit := item.(map[string]any)
				old := normalize(edit["oldText"].(string))
				key := foldEditText(old)
				if !strings.Contains(base, old) {
					old = key
				}
				start := strings.Index(base, old)
				if old == "" || start < 0 {
					return failure("oldText was not found. Read the file and try again."), nil
				}
				if strings.LastIndex(base, old) != start || key != "" && strings.Count(folded, key) > 1 {
					return failure("oldText must be unique. Include more context."), nil
				}
				changes = append(changes, editChange{start, start + len(old), normalize(edit["newText"].(string))})
			}
			sort.Slice(changes, func(i, j int) bool { return changes[i].start < changes[j].start })
			for i := 1; i < len(changes); i++ {
				if changes[i].start < changes[i-1].end {
					return failure("Overlapping edits. Merge them into one change."), nil
				}
			}
			if base != original {
				changes = widenEdits(original, base, changes)
			}
			// Map normalized offsets back to the original, retaining untouched line endings.
			var out strings.Builder
			out.Write(data[:len(data)-len(source)])
			pos, raw := 0, 0
			advance := func(to int) {
				for pos < to {
					if strings.HasPrefix(source[raw:], "\r\n") {
						raw++
					}
					raw++
					pos++
				}
			}
			crlf := strings.Contains(source, "\r\n")
			for _, c := range changes {
				from := raw
				advance(c.start)
				out.WriteString(source[from:raw])
				advance(c.end)
				if crlf {
					c.text = strings.ReplaceAll(c.text, "\n", "\r\n")
				}
				out.WriteString(c.text)
			}
			out.WriteString(source[raw:])
			if out.String() == string(data) {
				return failure("No changes made."), nil
			}
			if err := ctx.Err(); err != nil {
				return agent.ToolResult{}, err
			}
			if err := os.WriteFile(path, []byte(out.String()), 0644); err != nil {
				return failure("Cannot write edited file."), nil
			}
			return result(fmt.Sprintf("Successfully applied %d replacement(s).", len(edits))), nil
		})
	tool.PrepareArguments = prepareEditArguments
	tool.ExecutionMode = agent.ToolSequential
	return tool
}

type editChange struct {
	start, end int
	text       string
}

// Match compatibility characters, punctuation and line-end whitespace.
func foldEditText(text string) string {
	lines := strings.Split(norm.NFKC.String(text), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRightFunc(line, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' })
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0x2018 && r <= 0x201b:
			return '\''
		case r >= 0x201c && r <= 0x201f:
			return '"'
		case r >= 0x2010 && r <= 0x2015 || r == 0x2212:
			return '-'
		}
		return r
	}, strings.Join(lines, "\n"))
}

// Folding changes byte offsets but preserves line numbers. Group edits that
// touch the same lines so all other lines retain their original bytes.
func widenEdits(original, base string, changes []editChange) []editChange {
	starts := func(s string) []int {
		offsets := []int{0}
		for i := range len(s) {
			if s[i] == '\n' {
				offsets = append(offsets, i+1)
			}
		}
		return append(offsets, len(s))
	}
	src, dst := starts(base), starts(original)
	var groups []editChange
	for len(changes) > 0 {
		first := sort.SearchInts(src, changes[0].start+1) - 1
		last := sort.SearchInts(src, changes[0].end)
		pos := src[first]
		var text strings.Builder
		for len(changes) > 0 && changes[0].start < src[last] {
			c := changes[0]
			changes = changes[1:]
			text.WriteString(base[pos:c.start])
			text.WriteString(c.text)
			pos = c.end
			last = max(last, sort.SearchInts(src, c.end))
		}
		text.WriteString(base[pos:src[last]])
		groups = append(groups, editChange{dst[first], dst[last], text.String()})
	}
	return groups
}
