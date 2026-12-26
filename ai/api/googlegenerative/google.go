// Package googlegenerative implements Gemini's streamGenerateContent API.
package googlegenerative

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

// Options selects either a thinking level or a token budget.
type Options struct {
	ThinkingLevel  string
	ThinkingBudget *int
	ToolChoice     ai.ToolChoice
}

type object = map[string]any

// API binds a trusted root including the API version.
func API(baseURL string) ai.ProviderStreams {
	return api(func(ai.StreamOptions) (string, error) { return baseURL, nil })
}
func api(root func(ai.StreamOptions) (string, error)) ai.ProviderStreams {
	return wire.API(func(out *wire.Output, in ai.Context, opts ai.StreamOptions) (string, http.Header, any, wire.Decode, error) {
		baseURL, err := root(opts)
		if err != nil {
			return "", nil, nil, nil, err
		}
		m := out.Model
		endpoint := strings.TrimRight(baseURL, "/") + "/models/" + url.PathEscape(m.ID) + ":streamGenerateContent?alt=sse"
		headers := make(http.Header)
		if strings.HasPrefix(opts.APIKey, "Bearer ") {
			headers.Set("Authorization", opts.APIKey)
		} else if opts.APIKey != "" {
			headers.Set("X-Goog-Api-Key", opts.APIKey)
		}
		body, err := encode(m, in, opts)
		d := decoder{ids: make(map[string]bool)}
		return endpoint, headers, body, d.accept, err
	}, func(m ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.StreamOptions {
		base := wire.BaseOptions(m, in, opts)
		result := Options{ToolChoice: opts.ToolChoice}
		if m.Reasoning {
			effort, _ := wire.Reasoning(m, opts)
			if usesLevels(m.ID) {
				if effort == "" {
					effort = "minimal"
				}
				result.ThinkingLevel = strings.ToUpper(effort)
			} else {
				budget := googleBudget(m.ID, ai.ThinkingLevel(strings.ToLower(effort)), opts.ThinkingBudgets)
				result.ThinkingBudget = &budget
			}
		}
		base.ProtocolOptions = result
		return base
	})
}

func googleBudget(id string, level ai.ThinkingLevel, budgets map[ai.ThinkingLevel]int) int {
	if level == "" || level == ai.ThinkingOff {
		return 0
	}
	if level == ai.ThinkingXHigh || level == ai.ThinkingMax {
		level = ai.ThinkingHigh
	}
	if n, ok := budgets[level]; ok {
		return n
	}
	pro := strings.Contains(id, "2.5-pro")
	if !pro && !strings.Contains(id, "2.5-flash") {
		return -1
	}
	switch level {
	case ai.ThinkingMinimal:
		if strings.Contains(id, "2.5-flash-lite") {
			return 512
		}
		return 128
	case ai.ThinkingLow:
		return 2048
	case ai.ThinkingMedium:
		return 8192
	case ai.ThinkingHigh:
		if pro {
			return 32768
		}
		return 24576
	}
	return -1
}

func usesLevels(id string) bool {
	switch id {
	case "gemini-flash-latest", "gemini-flash-lite-latest":
		return true
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(id, "gemini-"), ".")
	major, _, _ = strings.Cut(major, "-")
	n, err := strconv.Atoi(major)
	return (strings.HasPrefix(id, "gemini-") && err == nil && n >= 3) || strings.HasPrefix(id, "gemma-4")
}

func encode(m ai.Model, in ai.Context, opts ai.StreamOptions) (object, error) {
	in = ai.ResolveTranscript(in, false)
	o, ok := opts.ProtocolOptions.(Options)
	if !ok && opts.ProtocolOptions != nil {
		return nil, errors.New("google: expected googlegenerative.Options")
	}
	var system, contents []object
	if in.SystemPrompt != "" {
		system = append(system, object{"text": in.SystemPrompt})
	}
	withIDs := usesLevels(m.ID) && strings.HasPrefix(m.ID, "gemini-") && !strings.HasSuffix(m.ID, "-latest")
	lastResult := false
	for _, msg := range ai.TransformMessages(in.Messages, m, wire.ToolID) {
		role := "user"
		var parts []object
		result := false
		switch x := msg.(type) {
		case ai.SystemMessage:
			if len(contents) == 0 {
				system = append(system, object{"text": x.Text})
				continue
			}
			parts = []object{{"text": x.Text}}
		case ai.UserMessage:
			parts = content(x.Content, withIDs)
		case ai.AssistantMessage:
			role = "model"
			parts = content(x.Content, withIDs)
		case ai.ToolResultMessage:
			result = true
			parts = functionResponse(x, withIDs)
		default:
			return nil, errors.New("google: unsupported message")
		}
		if len(parts) == 0 {
			continue
		}
		if result && lastResult {
			last := contents[len(contents)-1]
			last["parts"] = append(last["parts"].([]object), parts...)
		} else {
			contents = append(contents, object{"role": role, "parts": parts})
		}
		lastResult = result
	}
	body := object{"contents": contents}
	if len(system) > 0 {
		body["systemInstruction"] = object{"parts": system}
	}
	cfg := object{}
	if opts.MaxTokens > 0 {
		cfg["maxOutputTokens"] = opts.MaxTokens
	}
	if opts.Temperature != nil {
		cfg["temperature"] = *opts.Temperature
	}
	switch {
	case o.ThinkingLevel != "" && o.ThinkingBudget != nil:
		return nil, errors.New("google: choose a thinking level or a budget")
	case o.ThinkingLevel != "":
		cfg["thinkingConfig"] = object{"includeThoughts": true, "thinkingLevel": o.ThinkingLevel}
	case o.ThinkingBudget != nil:
		cfg["thinkingConfig"] = object{"includeThoughts": *o.ThinkingBudget != 0, "thinkingBudget": *o.ThinkingBudget}
	}
	if len(cfg) > 0 {
		body["generationConfig"] = cfg
	}
	var tools []object
	for _, t := range in.Tools {
		tools = append(tools, object{
			"name":                 t.Name,
			"description":          t.Description,
			"parametersJsonSchema": t.Parameters,
		})
	}
	if len(tools) > 0 {
		body["tools"] = []object{{"functionDeclarations": tools}}
		if o.ToolChoice != "" {
			mode := strings.ToUpper(string(o.ToolChoice))
			body["toolConfig"] = object{"functionCallingConfig": object{"mode": mode}}
		}
	}
	return body, nil
}

func content(blocks []ai.Content, withIDs bool) []object {
	var parts []object
	for _, b := range blocks {
		var p object
		var signature string
		switch x := b.(type) {
		case ai.TextContent:
			p = object{"text": x.Text}
			signature = x.TextSignature
		case ai.ThinkingContent:
			p = object{"thought": true, "text": x.Thinking}
			signature = x.ThinkingSignature
		case ai.ImageContent:
			p = object{"inlineData": object{"mimeType": x.MIMEType, "data": x.Data}}
		case ai.ToolCall:
			call := object{"name": x.Name, "args": x.Arguments}
			if withIDs {
				call["id"] = x.ID
			}
			p = object{"functionCall": call}
			signature = x.ThoughtSignature
		default:
			continue
		}
		if signature != "" {
			p["thoughtSignature"] = signature
		}
		parts = append(parts, p)
	}
	return parts
}

func functionResponse(msg ai.ToolResultMessage, withIDs bool) []object {
	var lines []string
	var images []object
	for _, p := range content(msg.Content, withIDs) {
		if text, ok := p["text"].(string); ok {
			lines = append(lines, text)
		}
		if p["inlineData"] != nil {
			images = append(images, p)
		}
	}
	key := "output"
	if msg.IsError {
		key = "error"
	}
	response := object{"name": msg.ToolName, "response": object{key: strings.Join(lines, "\n")}}
	if withIDs {
		response["id"] = msg.ToolCallID
		if len(images) > 0 {
			response["parts"] = images
		}
		images = nil
	}
	return append([]object{{"functionResponse": response}}, images...)
}

type part struct {
	Text             *string
	Thought          bool
	ThoughtSignature string
	FunctionCall     *struct {
		ID, Name string
		Args     json.RawMessage
	}
}

type decoder struct {
	ids   map[string]bool
	index int
}

func (d *decoder) accept(o *wire.Output, data []byte) error {
	var chunk struct {
		ResponseID, ModelVersion string
		Error                    json.RawMessage
		PromptFeedback           struct{ BlockReason string }
		Candidates               []struct {
			Content      struct{ Parts []part }
			FinishReason string
		}
		UsageMetadata *struct {
			PromptTokenCount, CachedContentTokenCount                 int
			CandidatesTokenCount, ThoughtsTokenCount, TotalTokenCount int
		}
	}
	if err := json.Unmarshal(data, &chunk); err != nil {
		return err
	}
	if len(chunk.Error) > 0 || chunk.PromptFeedback.BlockReason != "" {
		return o.Failure(data)
	}
	if chunk.ResponseID != "" {
		o.Msg.ResponseID = chunk.ResponseID
	}
	if chunk.ModelVersion != "" {
		o.Msg.ResponseModel = chunk.ModelVersion
	}
	if u := chunk.UsageMetadata; u != nil {
		o.Msg.Usage = ai.Usage{
			Input:       max(0, u.PromptTokenCount-u.CachedContentTokenCount),
			CacheRead:   u.CachedContentTokenCount,
			Output:      u.CandidatesTokenCount + u.ThoughtsTokenCount,
			Reasoning:   u.ThoughtsTokenCount,
			TotalTokens: u.TotalTokenCount,
		}
	}
	if len(chunk.Candidates) == 0 {
		return nil
	}
	c := chunk.Candidates[0]
	for _, p := range c.Content.Parts {
		if p.Text != nil {
			if err := o.Text(*p.Text, p.Thought, ""); err != nil {
				return err
			}
			// Gemini repeats complete signatures. Only the last non-empty value is replayed.
			if p.ThoughtSignature != "" {
				i := len(o.Msg.Content) - 1
				switch b := o.Msg.Content[i].(type) {
				case ai.ThinkingContent:
					b.ThinkingSignature = p.ThoughtSignature
					o.Msg.Content[i] = b
				case ai.TextContent:
					b.TextSignature = p.ThoughtSignature
					o.Msg.Content[i] = b
				}
			}
		}
		if f := p.FunctionCall; f != nil {
			id := f.ID
			for id == "" || d.ids[id] {
				d.index++
				id = fmt.Sprintf("%s_%d_%d", f.Name, o.Msg.Timestamp, d.index)
			}
			d.ids[id] = true
			call := ai.ToolCall{ID: id, Name: f.Name, ThoughtSignature: p.ThoughtSignature}
			if err := o.StartCall(call); err != nil {
				return err
			}
			if err := o.Arguments(string(f.Args)); err != nil {
				return err
			}
			if err := o.End(); err != nil {
				return err
			}
		}
	}
	switch c.FinishReason {
	case "":
		return nil
	case "STOP":
		return o.Finish(ai.StopReasonStop)
	case "MAX_TOKENS", "CONTINUATION":
		return o.Finish(ai.StopReasonLength)
	case "MALFORMED_RESPONSE":
		o.Msg.ErrorMessage = "Provider stopped with: MALFORMED_RESPONSE"
		return errors.New(o.Msg.ErrorMessage)
	default:
		return o.Failure(data)
	}
}
