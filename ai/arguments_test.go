package ai

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestArgumentSnapshots(t *testing.T) {
	var stream ToolCallArgumentsStream
	var saved []json.RawMessage
	steps := []struct{ fragment, expected string }{
		{`{"path":`, `{}`},
		{`"main.go","co`, `{"path":"main.go"}`},
		{`ntent":"package ma`, `{"path":"main.go","content":"package ma"}`},
		{`in\`, `{"path":"main.go","content":"package main"}`},
		{`n\u4`, `{"path":"main.go","content":"package main\n"}`},
		{`e2d","list":[{"x":t`, `{"path":"main.go","content":"package main\n\u4e2d","list":[{"x":true}]}`},
		{`rue},-3.5e+`, `{"path":"main.go","content":"package main\n\u4e2d","list":[{"x":true},-3.5]}`},
		{`2,nu`, `{"path":"main.go","content":"package main\n\u4e2d","list":[{"x":true},-3.5e+2,null]}`},
		{`ll,fal`, `{"path":"main.go","content":"package main\n\u4e2d","list":[{"x":true},-3.5e+2,null,false]}`},
		{`se]}`, `{"path":"main.go","content":"package main\n\u4e2d","list":[{"x":true},-3.5e+2,null,false]}`},
	}
	for _, step := range steps {
		saved = append(saved, stream.Append(step.fragment))
	}
	for i, step := range steps {
		if string(saved[i]) != step.expected {
			t.Errorf("%d: got %s want %s", i, saved[i], step.expected)
		}
	}
}

func TestLargeArgumentStream(t *testing.T) {
	var s ToolCallArgumentsStream
	s.Append(`{"x":"`)
	part := strings.Repeat("a", 4096)
	for range 64 {
		s.Append(part)
	}
	for range 500 {
		s.Append("x")
	}
	got := s.Append(`"}`)
	if !json.Valid(got) || !bytes.Equal(got, s.raw) {
		t.Error("final snapshot lagged")
	}
}

func FuzzArgumentStream(f *testing.F) {
	for _, v := range []string{`{"nested":[true,"x\\\"y",null,-1.23e-10]}`, `{"n":9007199254740993}`, `{"bad":`, `{"x":"中"}`, `[]`, `}{`} {
		f.Add(v)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 2048 {
			t.Skip()
		}
		var stream ToolCallArgumentsStream
		var preview json.RawMessage
		for i := 0; i < len(s); i++ {
			preview = stream.Append(s[i : i+1])
			if !utf8.Valid(preview) || !jsonObject(preview) {
				t.Fatalf("invalid preview: %q", preview)
			}
		}
		if string(stream.raw) != s {
			t.Fatal("modified input")
		}
		if utf8.Valid(stream.raw) && jsonObject(stream.raw) && !bytes.Equal(bytes.TrimSpace(preview), bytes.TrimSpace(stream.raw)) {
			t.Fatalf("final preview differs: %q", preview)
		}
	})
}
