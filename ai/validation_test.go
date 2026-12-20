package ai_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tokove/gi/ai"
)

func TestValidateToolCall(t *testing.T) {
	tool := ai.Tool{Name: "read", Parameters: json.RawMessage(`{
		"type":"object","required":["path","id"],"additionalProperties":false,
		"$defs":{"filename":{"type":"string","minLength":1}},
		"properties":{"path":{"$ref":"#/$defs/filename"},"id":{"type":"integer","minimum":1},
		"tags":{"type":"array","items":{"type":"string"}},"optional":{"type":"string"}}
	}`)}
	const text = `{"path":"a","id":"9007199254740993","tags":"x","optional":null}`
	call := ai.ToolCall{Name: "read", Arguments: json.RawMessage(text)}
	got, err := ai.ValidateToolCall([]ai.Tool{tool}, call)
	if err != nil {
		t.Fatal(err)
	}
	if got["id"] != json.Number("9007199254740993") || got["tags"].([]any)[0] != "x" || len(got) != 3 {
		t.Fatal(got)
	}
	got["path"] = "other"
	if string(call.Arguments) != text {
		t.Fatal("modified transcript")
	}
	for _, bad := range []string{`{"path":123,"id":1}`, `{"path":"a","id":0}`, `{"path":"a","id":1,"x":true}`, `{"id":1}`, `[]`, `null`, `{} {}`, `{"path":"a","id":"secret"}`} {
		call.Arguments = json.RawMessage(bad)
		if _, err := ai.ValidateToolArguments(tool, call); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid input %s: %v", bad, err)
		}
	}
	call.Arguments = json.RawMessage(text)
	call.ArgumentsError = "broken input"
	if _, err := ai.ValidateToolArguments(tool, call); err == nil {
		t.Fatal("accepted parse failure")
	}
	if _, err := ai.ValidateToolCall(nil, call); err == nil {
		t.Fatal("unknown tool")
	}
	call.ArgumentsError = ""
	for _, schema := range []string{`{"$ref":"file:///does-not-exist"}`, `{"type":"not-a-type"}`, `{`} {
		tool.Parameters = json.RawMessage(schema)
		if _, err := ai.ValidateToolArguments(tool, call); err == nil {
			t.Fatal(schema)
		}
	}
}
