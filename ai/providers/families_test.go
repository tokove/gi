package providers_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/classifier"
	"github.com/tokove/gi/ai/providers/cloudflareworkersai"
	"github.com/tokove/gi/ai/providers/openai"
	"github.com/tokove/gi/ai/providers/openrouter"
	"github.com/tokove/gi/ai/providers/radius"
	"github.com/tokove/gi/ai/providers/typesafe"
)

func TestImageCatalogAndRequests(t *testing.T) {
	ms := ai.NewModels()
	for _, p := range []ai.Provider{radius.New(), openrouter.New()} {
		if err := ms.SetProvider(p); err != nil {
			t.Fatal(err)
		}
	}
	images, err := ms.ModelsOfType(ai.ModelTypeImage)
	if err != nil || len(images) != 88 {
		t.Fatal(err, len(images))
	}
	seen := map[string]bool{}
	for _, m := range images {
		if seen[m.API] {
			continue
		}
		seen[m.API] = true
		t.Run(m.API, func(t *testing.T) {
			invalid := false
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("Accept") != "application/json" {
					t.Fatal("request headers")
				}
				var b map[string]any
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b["model"] != m.ID {
					t.Fatal(err, b)
				}
				if invalid {
					return response(`{"data":[{"b64_json":"abc"}],"output":[{"type":"unknown"}]}`), nil
				}
				switch r.URL.Path {
				case "/v1/image":
					if b["context"] == nil || b["options"].(map[string]any)["size"] != "1k" {
						t.Fatal(b)
					}
					return response(`{"responseId":"r","output":[{"type":"image","data":"YQ==","mimeType":"image/png"}],"usage":{"cost":{"total":0.3}}}`), nil
				case "/api/v1/images":
					if b["prompt"] != "draw" || b["resolution"] != "1k" || b["response_format"] != "b64_json" {
						t.Fatal(b)
					}
					return response(`{"data":[{"b64_json":"YQ==","media_type":"image/png"}],"usage":{"cost":0.3}}`), nil
				case "/api/v1/chat/completions":
					if b["stream"] != false || b["image_config"] == nil || b["modalities"] == nil {
						t.Fatal(b)
					}
					return response(`{"id":"r","choices":[{"message":{"content":"ok","images":[{"image_url":{"url":"data:image/png;base64,YQ=="}}]}}],"usage":{"cost":0.3,"is_byok":false}}`), nil
				default:
					t.Fatal(r.URL)
					return nil, nil
				}
			})}
			in := ai.ImagesContext{Input: []ai.Content{ai.TextContent{Text: "draw"}}}
			x := ai.ImagesOptions{StreamOptions: ai.StreamOptions{HTTPClient: client, APIKey: "test"}, Size: "1k"}
			got, err := ms.GenerateImages(context.Background(), m, in, x)
			if err != nil || len(got.Output) == 0 || got.Usage == nil || got.Usage.Cost.Total != 0.3 {
				t.Fatal(got, err)
			}
			if img, ok := got.Output[len(got.Output)-1].(ai.ImageContent); !ok || img.MIMEType != "image/png" || img.Data != "YQ==" {
				t.Fatal(got)
			}
			invalid = true
			if _, err := ms.GenerateImages(context.Background(), m, in, x); err == nil {
				t.Fatal("accepted invalid output")
			}
		})
	}
	if len(seen) != 3 {
		t.Fatal(seen)
	}
}

func TestClassifierProtocols(t *testing.T) {
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "account")
	ms := ai.NewModels()
	for _, p := range []ai.Provider{openai.New(), radius.New(), openrouter.New(), typesafe.New(), cloudflareworkersai.New()} {
		if err := ms.SetProvider(p); err != nil {
			t.Fatal(err)
		}
	}
	models, err := ms.ModelsOfType(ai.ModelTypeClassifier)
	if err != nil || len(models) != 62 {
		t.Fatal(err, len(models))
	}
	seen := map[string]bool{}
	for _, m := range models {
		if seen[m.Provider] {
			continue
		}
		seen[m.Provider] = true
		t.Run(m.Provider, func(t *testing.T) {
			invalid := false
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				var b map[string]any
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b["model"] != m.ID {
					t.Fatal(err, b)
				}
				if invalid {
					return response(`{"answers":{}}`), nil
				}
				switch r.URL.Path {
				case "/v1/decision":
					if b["context"] == nil {
						t.Fatal(b)
					}
					return response(`{"answers":{"ok":{"type":"bool","probability":0.8}},"usage":{"cost":{"total":1}}}`), nil
				case "/v1/decisions":
					if b["questions"].([]any)[0].(map[string]any)["type"] != "predicate" {
						t.Fatal(b)
					}
					return response(`{"answers":[{"type":"predicate","name":"ok","probability":0.8}],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4}}}`), nil
				case "/client/v4/accounts/account/ai/run":
					if b["input"] == nil {
						t.Fatal(b)
					}
					return response(`{"success":true,"result":{"state":"Completed","result":{"answers":{"ok":{"type":"noul","noul":0.8}}}}}`), nil
				case "/v1/systemone", "/api/v1/systemone":
					if b["questions"].(map[string]any)["ok"].(map[string]any)["type"] != "noul" {
						t.Fatal(b)
					}
					return response(`{"answers":{"ok":{"type":"noul","noul":0.8}}}`), nil
				default:
					t.Fatal(r.URL)
					return nil, nil
				}
			})}
			in := ai.ClassifierContext{Questions: map[string]ai.ClassifierQuestion{"ok": {Type: ai.QuestionBool, Criteria: map[string]string{"true": "yes", "false": "no"}}}}
			x := ai.StreamOptions{APIKey: "test", HTTPClient: client}
			got, err := ms.Classify(context.Background(), m, in, x)
			if err != nil || got.Answers["ok"].Probability != 0.8 || got.StopReason != ai.StopReasonStop {
				t.Fatal(err, got)
			}
			if m.Provider == "openai" && (got.Usage == nil || got.Usage.Input != 6) {
				t.Fatal(got)
			}
			invalid = true
			if _, err = ms.Classify(context.Background(), m, in, x); err == nil {
				t.Fatal("accepted missing answer")
			}
		})
	}
	if len(seen) != 5 {
		t.Fatal(seen)
	}
}

func TestLlamaClassifier(t *testing.T) {
	ms := ai.NewModels()
	m := ai.Model{Type: ai.ModelTypeClassifier, ID: "test", Provider: "local", API: "llama-cpp-classify"}
	if err := ms.SetProvider(ai.Provider{ID: "local", Models: []ai.Model{m}, Classifiers: map[string]ai.ClassifierFunc{m.API: classifier.LlamaCPP("http://localhost/v1")}}); err != nil {
		t.Fatal(err)
	}
	calls, depths := 0, 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		var b map[string]any
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
		switch r.URL.Path {
		case "/tokenize":
			switch b["content"] {
			case "\n":
				return response(`{"tokens":[0]}`), nil
			case "\nYes", "\nA", "\n0":
				return response(`{"tokens":[0,1]}`), nil
			default:
				return response(`{"tokens":[0,2]}`), nil
			}
		case "/apply-template":
			return response(`{"prompt":"test<think>"}`), nil
		case "/completion":
			depths++
			if !strings.HasSuffix(b["prompt"].(string), "</think>") {
				t.Fatal(b)
			}
			if b["n_probs"] == float64(256) {
				return response(`{"completion_probabilities":[{"top_logprobs":[{"id":1,"logprob":0}]}]}`), nil
			}
			return response(`{"completion_probabilities":[{"top_logprobs":[{"id":1,"logprob":0},{"id":2,"logprob":-1.0986122886681098}]}]}`), nil
		default:
			t.Fatal(r.URL)
			return nil, nil
		}
	})}
	in := ai.ClassifierContext{Questions: map[string]ai.ClassifierQuestion{
		"yes":    {Type: ai.QuestionBool, Criteria: map[string]string{"true": "yes", "false": "no"}},
		"choice": {Type: ai.QuestionChoice, Criteria: map[string]string{"b": "second", "a": "first"}},
		"score":  {Type: ai.QuestionScore, Levels: []string{"bad", "good"}},
	}}
	x := ai.StreamOptions{HTTPClient: client}
	temp := 0.0
	x.Temperature = &temp
	if _, err := ms.Classify(context.Background(), m, in, x); err == nil || calls != 0 {
		t.Fatal("invalid temperature")
	}
	temp = 1
	got, err := ms.Classify(context.Background(), m, in, x)
	a := got.Answers
	if err != nil || math.Abs(a["yes"].Probability-0.75) > 1e-6 || a["choice"].Choice != "a" || math.Abs(a["score"].Score-0.25) > 1e-6 || depths != 6 {
		t.Fatal(err, got, depths)
	}
}
