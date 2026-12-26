package openairesponses

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/tokove/gi/ai"
	"net/http"
	"strings"
)

// CodexAPI binds Codex over SSE, sharing the Responses event decoder.
func CodexAPI(baseURL string) ai.ProviderStreams {
	baseURL = strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/responses")
	if !strings.HasSuffix(baseURL, "/codex") {
		baseURL += "/codex"
	}
	return api(baseURL, true)
}

func codex(body obj, h http.Header, o ai.StreamOptions) error {
	token := o.APIKey
	if token == "" {
		token = strings.TrimPrefix(o.Headers.Get("Authorization"), "Bearer ")
		h.Set("Authorization", "Bearer "+token)
	}
	// The account claim is routing metadata only. The server authenticates the token.
	if o.Headers.Get("ChatGPT-Account-Id") == "" {
		parts := strings.Split(token, ".")
		var claims struct {
			Auth struct {
				ID string `json:"chatgpt_account_id"`
			} `json:"https://api.openai.com/auth"`
		}
		if len(parts) == 3 {
			data, _ := base64.RawURLEncoding.DecodeString(parts[1])
			if json.Unmarshal(data, &claims) != nil {
				return errors.New("codex: malformed token claims")
			}
		}
		if claims.Auth.ID == "" {
			return errors.New("codex: missing account ID")
		}
		h.Set("ChatGPT-Account-Id", claims.Auth.ID)
	}
	h.Set("Originator", "gi")
	h.Set("OpenAI-Beta", "responses=experimental")
	if o.SessionID != "" {
		h.Set("Session-Id", o.SessionID)
		h.Set("X-Client-Request-Id", o.SessionID)
	}
	if system, ok := body["instructions"].(string); ok {
		items, ok := body["input"].([]obj)
		if !ok {
			return errors.New("codex: invalid input")
		}
		body["input"] = append([]obj{{"role": "developer", "content": system}}, items...)
		delete(body, "instructions")
	}
	body["parallel_tool_calls"] = true
	body["include"] = []string{"reasoning.encrypted_content"}
	body["text"] = obj{"verbosity": "low"}
	if body["tool_choice"] == nil {
		body["tool_choice"] = "auto"
	}
	return nil
}
