package ai

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// ToolCallArgumentsStream retains one call's exact input for final validation.
// The zero value is ready to use by one goroutine at a time. A
// preview closes the containers after the last displayable value, leaving
// dangling object keys, commas and incomplete escape sequences out.
type ToolCallArgumentsStream struct {
	raw                  []byte
	closers              []byte
	cut                  int
	tail                 string
	prev                 byte
	quoted, key, escaped bool
	unicodeLeft          int
	complete             bool

	preview json.RawMessage
	credit  int
}

// Append returns a read-only preview. Never execute a partial tool call.
func (a *ToolCallArgumentsStream) Append(fragment string) json.RawMessage {
	if a.preview == nil {
		a.preview = json.RawMessage("{}")
	}
	if fragment == "" {
		return a.preview
	}
	start := len(a.raw)
	a.raw = append(a.raw, fragment...)
	if a.complete {
		return a.preview
	}
	for i := start; i < len(a.raw); i++ {
		a.step(i, a.raw[i])
		if a.complete {
			break
		}
	}

	// RawMessage snapshots need a private contiguous buffer. Limit copying
	// for long calls split into many tiny deltas. Closing the root always
	// refreshes the preview. All original deltas are still emitted.
	a.credit += 1024 + 8*len(fragment)
	size := a.cut + len(a.tail) + len(a.closers)
	if a.cut == 0 || (!a.complete && size > a.credit) {
		return a.preview
	}
	a.credit -= size
	out := make(json.RawMessage, 0, size)
	out = append(out, a.raw[:a.cut]...)
	out = append(out, a.tail...)
	for i := len(a.closers) - 1; i >= 0; i-- {
		out = append(out, a.closers[i])
	}
	if utf8.Valid(out) && jsonObject(out) {
		a.preview = out
	}
	return a.preview
}

func (a *ToolCallArgumentsStream) step(i int, b byte) {
	if a.quoted {
		switch {
		case a.unicodeLeft > 0:
			a.unicodeLeft--
		case a.escaped:
			a.escaped = false
			if b == 'u' {
				a.unicodeLeft = 4
			}
		case b == '\\':
			a.escaped = true
		case b == '"':
			a.quoted = false
			a.tail = ""
			a.prev = b
		}
		if !a.key && !a.escaped && a.unicodeLeft == 0 {
			a.cut = i + 1
		}
		return
	}
	switch b {
	case ' ', '\n', '\t', '\r':
		return
	case '{', '[':
		closeByte := byte('}')
		if b == '[' {
			closeByte = ']'
		}
		a.closers = append(a.closers, closeByte)
		a.cut, a.tail = i+1, ""
	case '}', ']':
		n := len(a.closers)
		if n == 0 || a.closers[n-1] != b {
			a.complete = true
			return
		}
		a.closers = a.closers[:n-1]
		a.cut, a.tail = i+1, ""
		a.complete = n == 1
	case '"':
		a.quoted = true
		a.key = len(a.closers) > 0 && a.closers[len(a.closers)-1] == '}' && (a.prev == '{' || a.prev == ',')
		if !a.key {
			a.cut, a.tail = i+1, "\""
		}
	case 't':
		a.cut, a.tail = i+1, "rue"
	case 'f':
		a.cut, a.tail = i+1, "alse"
	case 'n':
		a.cut, a.tail = i+1, "ull"
	default:
		if a.tail != "" && a.tail[0] == b {
			a.cut, a.tail = i+1, a.tail[1:]
		} else if b >= '0' && b <= '9' {
			// A trailing decimal point, exponent or sign stays hidden until
			// its next digit arrives.
			a.cut, a.tail = i+1, ""
		}
	}
	a.prev = b
}

func jsonObject(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && b[0] == '{' && json.Valid(b)
}

// Replace accepts a complete provider snapshot. It returns the preview and
// any missing suffix. A correction replaces earlier input without inventing
// an append-only delta. The final call always uses the latest snapshot.
func (a *ToolCallArgumentsStream) Replace(text string) (json.RawMessage, string) {
	if strings.HasPrefix(text, string(a.raw)) {
		delta := text[len(a.raw):]
		return a.Append(delta), delta
	}
	*a = ToolCallArgumentsStream{}
	return a.Append(text), ""
}

// Finish sets the final arguments or marks the call invalid.
func (a *ToolCallArgumentsStream) Finish(call ToolCall) ToolCall {
	call.Arguments = json.RawMessage("{}")
	if len(bytes.TrimSpace(a.raw)) > 0 {
		if jsonObject(a.raw) {
			call.Arguments = a.raw
		} else {
			call.ArgumentsError = "expected a JSON object"
		}
	}
	return call
}
