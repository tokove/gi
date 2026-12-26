// Package classifier implements the Pi, OpenAI and System One decision APIs.
package classifier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

type object = map[string]any

// API binds the decision protocol selected by Model.API to a trusted base URL.
func API(baseURL string) ai.ClassifierFunc {
	return func(ctx context.Context, m ai.Model, in ai.ClassifierContext, x ai.StreamOptions) (ai.ClassifierResult, error) {
		var out ai.ClassifierResult
		if len(in.Images) > 0 && !slices.Contains(m.Input, "image") {
			return out, errors.New("classifier: model does not support images")
		}
		if len(in.Questions) == 0 {
			return out, errors.New("classifier: missing questions")
		}
		if in.State == nil {
			in.State = object{}
		}
		for id, q := range in.Questions {
			if err := validate(id, q); err != nil {
				return out, err
			}
		}
		var body response
		path, payload, h, err := request(m, in, x)
		if err != nil {
			return out, err
		}
		if err = wire.PostJSON(ctx, m, strings.TrimRight(baseURL, "/")+path, payload, h, x, &body); err != nil {
			return out, err
		}
		if m.API == "cloudflare-workers-ai-system-one" {
			if body.Success == nil || !*body.Success || body.Result == nil {
				return out, errors.New("classifier: Cloudflare error")
			}
			body = *body.Result
			if body.Answers == nil {
				if body.State != "Completed" || body.Result == nil {
					return out, errors.New("classifier: Cloudflare run incomplete")
				}
				body = *body.Result
			}
		}
		out.ResponseID = body.ID
		if body.ResponseID != "" {
			out.ResponseID = body.ResponseID
		}
		out.Usage, err = usage(body.Usage, m)
		if err != nil {
			return out, err
		}
		out.Answers, err = answers(m.API, body.Answers, in.Questions)
		return out, err
	}
}
func validate(id string, q ai.ClassifierQuestion) error {
	switch q.Type {
	case ai.QuestionChoice:
		if len(q.Criteria) > 0 {
			return nil
		}
	case ai.QuestionScore:
		if len(q.Levels) > 0 {
			return nil
		}
	case ai.QuestionBool:
		_, t := q.Criteria["true"]
		_, f := q.Criteria["false"]
		if t && f && len(q.Criteria) == 2 {
			return nil
		}
	}
	return fmt.Errorf("classifier: invalid criteria for %q", id)
}

func request(m ai.Model, in ai.ClassifierContext, x ai.StreamOptions) (string, object, http.Header, error) {
	if m.API == "openai-decisions" {
		return decisions(m, in)
	}
	questions := object{}
	for id, q := range in.Questions {
		item := object{"type": q.Type, "instructions": q.Instructions, "criteria": q.Criteria}
		if q.Type == ai.QuestionScore {
			item["criteria"] = q.Levels
		}
		if q.Type == ai.QuestionBool && m.API != "pi-decision" {
			item["type"] = "noul"
		}
		questions[id] = item
	}
	input := object{"state": in.State, "questions": questions}
	if m.API == "pi-decision" {
		if len(in.Images) > 0 {
			imgs := make([]object, len(in.Images))
			for i, b := range in.Images {
				imgs[i] = object{"type": "image", "mimeType": b.MIMEType, "data": b.Data}
			}
			input["images"] = imgs
		}
		body := object{"model": m.ID, "context": input}
		if x.SessionID != "" {
			body["options"] = object{"sessionId": x.SessionID}
		}
		return "/decision", body, nil, nil
	}
	cf := m.API == "cloudflare-workers-ai-system-one"
	if !cf && m.API != "typesafe-system-one" {
		return "", nil, nil, errors.New("classifier: unsupported protocol")
	}
	h := http.Header{}
	if len(in.Images) > 0 {
		var state []any
		var urls []string
		assets := object{}
		for i, b := range in.Images {
			switch {
			case cf && strings.HasPrefix(m.ID, "@cf/cloudflare/clef"):
				urls = append(urls, dataURL(b))
			case m.Provider == "openrouter":
				state = append(state, object{"type": "image_url", "image_url": object{"url": dataURL(b)}})
			default:
				if b.MIMEType != "image/jpeg" && b.MIMEType != "image/png" {
					return "", nil, nil, errors.New("classifier: expected JPEG or PNG")
				}
				name := fmt.Sprintf("<image-%d>", i+1)
				assets[name] = object{"type": "image", "format": strings.TrimPrefix(b.MIMEType, "image/"), "data_base64": b.Data}
				state = append(state, name)
			}
		}
		if len(assets) > 0 {
			input["assets"] = assets
			if !cf {
				h.Set("TypeSafe-Danger-Zone-Images", "true")
			}
		}
		if len(state) > 0 {
			input["state"] = append(state, in.State)
		}
		if len(urls) > 0 {
			input["images"] = urls
		}
	}
	if cf {
		return "/run", object{"model": m.ID, "input": input}, h, nil
	}
	input["model"] = m.ID
	return "/systemone", input, h, nil
}
func dataURL(b ai.ImageContent) string { return "data:" + b.MIMEType + ";base64," + b.Data }
func decisions(m ai.Model, in ai.ClassifierContext) (string, object, http.Header, error) {
	if len(in.Images) > 128 {
		return "", nil, nil, errors.New("decisions: at most 128 images")
	}
	state, err := json.Marshal(in.State)
	if err != nil {
		return "", nil, nil, err
	}
	body := object{"model": m.ID, "input": string(state)}
	if len(in.Images) > 0 {
		parts := []object{{"type": "input_text", "text": string(state)}}
		for _, b := range in.Images {
			parts = append(parts, object{"type": "input_image", "image_url": dataURL(b)})
		}
		body["input"] = []object{{"role": "user", "content": parts}}
	}
	var questions []object
	for _, id := range slices.Sorted(maps.Keys(in.Questions)) {
		q := in.Questions[id]
		item := object{"type": q.Type, "name": id, "instructions": q.Instructions}
		switch q.Type {
		case ai.QuestionChoice:
			var choices []object
			for _, k := range slices.Sorted(maps.Keys(q.Criteria)) {
				c := object{"value": k}
				if q.Criteria[k] != "" {
					c["description"] = q.Criteria[k]
				}
				choices = append(choices, c)
			}
			item["choices"] = choices
		case ai.QuestionScore:
			levels := make([]object, len(q.Levels))
			for i, v := range q.Levels {
				levels[i] = object{"label": v}
			}
			item["levels"] = levels
		case ai.QuestionBool:
			item["type"] = "predicate"
			var descriptions []string
			if v := q.Criteria["true"]; v != "" {
				descriptions = append(descriptions, "True means: "+v)
			}
			if v := q.Criteria["false"]; v != "" {
				descriptions = append(descriptions, "False means: "+v)
			}
			if len(descriptions) > 0 {
				item["instructions"] = q.Instructions + "\n\n" + strings.Join(descriptions, "\n")
			}
		}
		questions = append(questions, item)
	}
	body["questions"] = questions
	return "/decisions", body, nil, nil
}
