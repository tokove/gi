package providers_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"net/http"
	"strings"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/providers/amazonbedrock"
	"github.com/tokove/gi/ai/providers/googleaiultra"
	"github.com/tokove/gi/ai/providers/radius"
)

func bedrockFrames(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer

	for _, frame := range [][2]string{
		{"messageStart", `{"role":"assistant"}`},
		{"contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"ok"}}`},
		{"contentBlockStop", `{"contentBlockIndex":0}`},
		{"contentBlockStart", `{"contentBlockIndex":1,"start":{"toolUse":{"toolUseId":"id","name":"read"}}}`},
		{"contentBlockDelta", `{"contentBlockIndex":1,"delta":{"toolUse":{"input":"{\"n\":1}"}}}`},
		{"contentBlockStop", `{"contentBlockIndex":1}`},
		{"messageStop", `{"stopReason":"tool_use"}`},
		{"metadata", `{"usage":{"inputTokens":4,"outputTokens":3,"totalTokens":7}}`},
	} {
		header := []byte("\x0b:event-type\x07\x00")
		header = append(header, byte(len(frame[0])))
		header = append(header, frame[0]...)
		data := binary.BigEndian.AppendUint32(nil, uint32(16+len(header)+len(frame[1])))
		data = binary.BigEndian.AppendUint32(data, uint32(len(header)))
		data = binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(data))
		data = append(data, header...)
		data = append(data, frame[1]...)
		buf.Write(binary.BigEndian.AppendUint32(data, crc32.ChecksumIEEE(data)))
	}
	return buf.String()
}

func TestAdditionalProtocols(t *testing.T) {
	t.Setenv("AWS_REGION", "us-west-2")
	for _, p := range []ai.Provider{radius.New(), googleaiultra.New(), amazonbedrock.New()} {
		t.Run(p.ID, func(t *testing.T) {
			ms := ai.NewModels()
			if err := ms.SetProvider(p); err != nil {
				t.Fatal(err)
			}
			m := p.Models[0]
			var body string
			switch p.ID {
			case "radius":
				body = `{"type":"start"}
{"type":"text_start","contentIndex":0}
{"type":"text_delta","contentIndex":0,"delta":"ok"}
{"type":"text_end","contentIndex":0,"content":"ok"}
{"type":"toolcall_start","contentIndex":1,"id":"id","toolName":"read"}
{"type":"toolcall_delta","contentIndex":1,"delta":"{\"n\":1}"}
{"type":"toolcall_end","contentIndex":1,"toolCall":{"id":"id","name":"read","arguments":{"n":1}}}
{"type":"done","reason":"toolUse","usage":{"totalTokens":7,"cost":{"total":0.3}}}`
			case "google-ai-ultra":
				body = `{"event_type":"step.start","index":0,"step":{"type":"model_output"}}
{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"ok"}}
{"event_type":"step.start","index":1,"step":{"type":"function_call","id":"id","name":"read"}}
{"event_type":"step.stop","index":0}
{"event_type":"step.delta","index":1,"delta":{"type":"arguments_delta","arguments":"{\"n\":1}"}}
{"event_type":"step.stop","index":1}
{"event_type":"interaction.completed","interaction":{"status":"requires_action","usage":{"total_tokens":7,"total_input_tokens":4,"total_cached_tokens":1,"total_thought_tokens":2}}}`
			case "amazon-bedrock":
				body = bedrockFrames(t)
			}
			if p.ID != "amazon-bedrock" {
				body = "data: " + strings.ReplaceAll(body, "\n", "\n\ndata: ") + "\n\n"
			}
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "Bearer test" {
					t.Fatal("missing bearer")
				}
				var b map[string]any
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Fatal(err)
				}
				switch p.ID {
				case "amazon-bedrock":
					if r.URL.Host != "bedrock-runtime.us-west-2.amazonaws.com" || b["toolConfig"] == nil {
						t.Fatal("bad Bedrock request")
					}
				case "radius":
					if r.URL.Path != "/v1/messages" || b["context"] == nil {
						t.Fatal("bad Pi request")
					}
				case "google-ai-ultra":
					if r.URL.Path != "/v1beta/interactions:createPerUserQuota" || b["system_instruction"] != "rules" || b["store"] != false {
						t.Fatal("bad Google request")
					}
				}
				return response(body), nil
			})}
			in := ai.Context{SystemPrompt: "rules", Messages: []ai.Message{ai.User("hello")}, Tools: []ai.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}}
			opts := ai.SimpleStreamOptions{StreamOptions: ai.StreamOptions{APIKey: "test", HTTPClient: client}}
			got, err := ms.CompleteSimple(context.Background(), m, in, opts)
			if err != nil || got.Text() != "ok" || got.StopReason != ai.StopReasonToolUse || got.Usage.TotalTokens != 7 || len(got.Content) != 2 {
				t.Fatal(err, got)
			}
			if call, ok := got.Content[1].(ai.ToolCall); !ok || string(call.Arguments) != `{"n":1}` || call.ID != "id" {
				t.Fatal(call)
			}
			if p.ID == "radius" && got.Usage.Cost.Total != 0.3 {
				t.Fatal(got.Usage)
			}
			if p.ID == "google-ai-ultra" && (got.Usage.Input != 3 || got.Usage.Reasoning != 2) {
				t.Fatal(got.Usage)
			}
			if p.ID == "amazon-bedrock" {
				corrupt := []byte(body)
				corrupt[len(corrupt)-1] ^= 1
				original := body
				body = string(corrupt)
				if _, err := ms.CompleteSimple(context.Background(), m, in, opts); err == nil {
					t.Fatal("accepted damaged checksum")
				}
				body = original
			}
			body = body[:len(body)/2]
			if _, err = ms.CompleteSimple(context.Background(), m, in, opts); err == nil {
				t.Fatal("accepted truncated response")
			}
		})
	}
}

func TestBedrockSign(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-2")
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "example")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "example")
	t.Setenv("AWS_PROFILE", "")
	p := amazonbedrock.New()
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.Header.Get("Authorization"), "/us-east-2/bedrock/aws4_request") {
			t.Fatal("not signed")
		}
		return response(bedrockFrames(t)), nil
	})}
	if _, err := p.API.Stream(context.Background(), p.Models[0], ai.Context{}, ai.StreamOptions{HTTPClient: client}).Result(); err != nil {
		t.Fatal(err)
	}
}
