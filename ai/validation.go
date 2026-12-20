package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ValidateToolCall looks up a tool and returns detached arguments for execution.
// Hosts must still authorize the operation. Numeric values use json.Number.
func ValidateToolCall(tools []Tool, call ToolCall) (map[string]any, error) {
	for _, t := range tools {
		if t.Name == call.Name {
			return ValidateToolArguments(t, call)
		}
	}
	return nil, fmt.Errorf("ai: unknown tool %q", call.Name)
}

// ValidateToolArguments checks a call against its tool's JSON Schema without
// modifying the transcript. References must be local to the supplied schema.
func ValidateToolArguments(tool Tool, call ToolCall) (map[string]any, error) {
	if tool.Name == "" || tool.Name != call.Name {
		return nil, errors.New("ai: mismatched tool name")
	}
	if call.ArgumentsError != "" {
		return nil, fmt.Errorf("ai: malformed arguments for tool %q", tool.Name)
	}
	input, err := jsonschema.UnmarshalJSON(bytes.NewReader(call.Arguments))
	args, ok := input.(map[string]any)
	if err != nil || !ok {
		return nil, fmt.Errorf("ai: expected JSON object for tool %q", tool.Name)
	}
	schema, err := compileParameters(tool.Parameters)
	if err != nil {
		return nil, fmt.Errorf("ai: invalid parameter schema for tool %q: %w", tool.Name, err)
	}
	normalizeArguments(schema, args)
	if err := schema.Validate(args); err != nil {
		// Schema diagnostics may contain the actual input. Keep the location
		// and failed constraint, without echoing values into the transcript.
		var v *jsonschema.ValidationError
		if errors.As(err, &v) {
			for len(v.Causes) > 0 {
				v = v.Causes[0]
			}
			return nil, fmt.Errorf("ai: tool %q argument /%s failed %s", tool.Name, strings.Join(v.InstanceLocation, "/"), strings.Join(v.ErrorKind.KeywordPath(), "/"))
		}
		return nil, fmt.Errorf("ai: invalid arguments for tool %q", tool.Name)
	}
	return args, nil
}

func compileParameters(raw json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(nil)
	const uri = "https://gi.invalid/parameters"
	if err := compiler.AddResource(uri, doc); err != nil {
		return nil, err
	}
	return compiler.Compile(uri)
}

// Only coerce unambiguous property types. Leave unions and references to the
// validator. The normalized value must still pass the complete schema.
func normalizeArguments(s *jsonschema.Schema, args map[string]any) {
	for name, v := range args {
		prop := s.Properties[name]
		if prop == nil || prop.Types == nil {
			continue
		}
		types := prop.Types.ToStrings()
		if len(types) != 1 {
			continue
		}
		if v == nil && types[0] != "null" && !slices.Contains(s.Required, name) {
			delete(args, name)
			continue
		}
		switch types[0] {
		case "integer", "number":
			if text, ok := v.(string); ok {
				if n, err := jsonschema.UnmarshalJSON(strings.NewReader(text)); err == nil {
					if number, ok := n.(json.Number); ok {
						args[name] = number
					}
				}
			}
		case "array":
			if _, ok := v.([]any); !ok && v != nil {
				args[name] = []any{v}
			}
		case "object":
			if obj, ok := v.(map[string]any); ok {
				normalizeArguments(prop, obj)
			}
		}
	}
}
