// Package images implements Pi and OpenRouter inline image generation.
package images

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

type object = map[string]any

// Pi binds the Pi Image endpoint under a versioned gateway.
func Pi(baseURL string) ai.ImagesFunc {
	return func(ctx context.Context, m ai.Model, in ai.ImagesContext, x ai.ImagesOptions) (ai.AssistantImages, error) {
		var out ai.AssistantImages
		input := make([]object, 0, len(in.Input))
		for _, c := range in.Input {
			switch b := c.(type) {
			case ai.TextContent:
				input = append(input, object{"type": "text", "text": b.Text})
			case ai.ImageContent:
				if !slices.Contains(m.Input, "image") {
					return out, errors.New("pi-image: model does not accept images")
				}
				input = append(input, object{"type": "image", "mimeType": b.MIMEType, "data": b.Data})
			default:
				return out, errors.New("pi-image: unsupported input")
			}
		}
		params := object{"model": m.ID, "context": object{"input": input}}
		options := object{}
		if x.AspectRatio != "" {
			options["aspectRatio"] = x.AspectRatio
		}
		if x.Size != "" {
			options["size"] = x.Size
		}
		if x.SessionID != "" {
			options["sessionId"] = x.SessionID
		}
		if len(options) > 0 {
			params["options"] = options
		}
		var body struct {
			ResponseID string
			Usage      *ai.Usage
			Output     []struct {
				Type, Data, MIMEType string
				Text                 *string
			}
		}
		if err := wire.PostJSON(ctx, m, strings.TrimRight(baseURL, "/")+"/image", params, nil, x.StreamOptions, &body); err != nil {
			return out, err
		}
		out.ResponseID, out.Usage = body.ResponseID, body.Usage
		if body.Output == nil {
			return out, errors.New("pi-image: missing output")
		}
		var blocks []ai.Content
		for _, v := range body.Output {
			switch {
			case v.Type == "text" && v.Text != nil:
				blocks = append(blocks, ai.TextContent{Text: *v.Text})
			case v.Type == "image" && v.Data != "" && v.MIMEType != "":
				blocks = append(blocks, ai.ImageContent{Data: v.Data, MIMEType: v.MIMEType})
			default:
				return out, errors.New("pi-image: invalid output block")
			}
		}
		out.Output = blocks
		return out, nil
	}
}

type imageUsage struct {
	Prompt        int `json:"prompt_tokens"`
	Completion    int `json:"completion_tokens"`
	Total         int `json:"total_tokens"`
	PromptDetails struct {
		Cached  int `json:"cached_tokens"`
		Written int `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionDetails struct {
		Reasoning int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	Cost *float64
}

func (u *imageUsage) usage(m ai.Model) *ai.Usage {
	if u == nil {
		return nil
	}
	w := max(0, u.PromptDetails.Written)
	r := max(0, u.PromptDetails.Cached-w)
	v := ai.Usage{Input: max(0, u.Prompt-r-w), Output: u.Completion, CacheWrite: w, CacheRead: r, Reasoning: u.CompletionDetails.Reasoning, TotalTokens: max(u.Total, u.Prompt+u.Completion)}
	v.Cost = ai.CalculateCost(m, v)
	if u.Cost != nil && *u.Cost >= 0 {
		v.Cost.Total = *u.Cost
	}
	return &v
}

// OpenRouter binds the Images and Chat Completions image protocols by model API.
func OpenRouter(baseURL string) ai.ImagesFunc {
	return func(ctx context.Context, m ai.Model, in ai.ImagesContext, x ai.ImagesOptions) (ai.AssistantImages, error) {
		var out ai.AssistantImages
		var texts []string
		var refs, parts []object
		for _, c := range in.Input {
			switch b := c.(type) {
			case ai.TextContent:
				texts = append(texts, b.Text)
				parts = append(parts, object{"type": "text", "text": b.Text})
			case ai.ImageContent:
				if !slices.Contains(m.Input, "image") {
					return out, errors.New("openrouter: model does not accept images")
				}
				ref := object{"type": "image_url", "image_url": object{"url": "data:" + b.MIMEType + ";base64," + b.Data}}
				refs = append(refs, ref)
				parts = append(parts, ref)
			default:
				return out, errors.New("openrouter: unsupported input")
			}
		}
		params := object{"model": m.ID}
		root := strings.TrimRight(baseURL, "/")
		if m.API == "openrouter-chat-images" {
			params["stream"] = false
			params["messages"] = []object{{"role": "user", "content": parts}}
			params["modalities"] = m.Output
			cfg := object{}
			if x.AspectRatio != "" {
				cfg["aspect_ratio"] = x.AspectRatio
			}
			if x.Size != "" {
				cfg["image_size"] = x.Size
			}
			if len(cfg) > 0 {
				params["image_config"] = cfg
			}
			return chat(ctx, m, root+"/chat/completions", params, x.StreamOptions)
		}
		prompt := strings.TrimSpace(strings.Join(texts, "\n\n"))
		if prompt == "" {
			return out, errors.New("openrouter: expected image prompt")
		}
		params["prompt"] = prompt
		params["response_format"] = "b64_json"
		if x.Size != "" {
			params["resolution"] = x.Size
		}
		if x.AspectRatio != "" {
			params["aspect_ratio"] = x.AspectRatio
		}
		if len(refs) > 0 {
			params["input_references"] = refs
		}
		var body struct {
			ID    string
			Usage *imageUsage
			Error *json.RawMessage
			Data  []struct {
				B64   string `json:"b64_json"`
				Media string `json:"media_type"`
			}
		}
		if err := wire.PostJSON(ctx, m, root+"/images", params, nil, x.StreamOptions, &body); err != nil {
			return out, err
		}
		out.ResponseID, out.Usage = body.ID, body.Usage.usage(m)
		if body.Error != nil || len(body.Data) == 0 {
			return out, errors.New("openrouter: no generated images")
		}
		var blocks []ai.Content
		for _, item := range body.Data {
			b, ok := inline(item.B64)
			if !ok {
				b = ai.ImageContent{Data: item.B64, MIMEType: item.Media}
			}
			if b.Data == "" || !strings.HasPrefix(b.MIMEType, "image/") {
				return out, errors.New("openrouter: invalid inline image")
			}
			blocks = append(blocks, b)
		}
		out.Output = blocks
		return out, nil
	}
}
func inline(s string) (ai.ImageContent, bool) {
	mime, data, ok := strings.Cut(s, ";base64,")
	return ai.ImageContent{MIMEType: strings.TrimPrefix(mime, "data:"), Data: data}, ok && strings.HasPrefix(mime, "data:image/") && data != ""
}
func chat(ctx context.Context, m ai.Model, url string, params object, x ai.StreamOptions) (ai.AssistantImages, error) {
	var out ai.AssistantImages
	var body struct {
		ID      string
		Usage   *imageUsage
		Error   *json.RawMessage
		Choices []struct {
			Error   *json.RawMessage
			Finish  string `json:"finish_reason"`
			Message struct {
				Content string
				Images  []struct {
					ImageURL json.RawMessage `json:"image_url"`
				}
			}
		}
	}
	if err := wire.PostJSON(ctx, m, url, params, nil, x, &body); err != nil {
		return out, err
	}
	out.ResponseID, out.Usage = body.ID, body.Usage.usage(m)
	if len(body.Choices) == 0 || body.Error != nil {
		return out, errors.New("openrouter: no choices")
	}
	c := body.Choices[0]
	if c.Error != nil || c.Finish != "" && c.Finish != "stop" {
		return out, errors.New("openrouter: incomplete image response")
	}
	if c.Message.Content != "" {
		out.Output = append(out.Output, ai.TextContent{Text: c.Message.Content})
	}
	for _, img := range c.Message.Images {
		var ref struct{ URL string }
		if json.Unmarshal(img.ImageURL, &ref) != nil {
			if json.Unmarshal(img.ImageURL, &ref.URL) != nil {
				continue
			}
		}
		if b, ok := inline(ref.URL); ok {
			out.Output = append(out.Output, b)
		}
	}
	if len(out.Output) == 0 {
		return out, errors.New("openrouter: missing inline output")
	}
	return out, nil
}
