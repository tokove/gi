package providers_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/providers/amazonbedrock"
	"github.com/tokove/gi/ai/providers/azure"
	"github.com/tokove/gi/ai/providers/googlevertex"
	"github.com/tokove/gi/ai/providers/openai"
	"github.com/tokove/gi/ai/providers/openaicodex"
)

func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}
func TestCloudBindings(t *testing.T) {
	t.Setenv("AZURE_OPENAI_BASE_URL", "https://demo.openai.azure.com/openai")
	t.Setenv("AZURE_OPENAI_API_VERSION", "v1")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "global")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "demo")
	for _, p := range []ai.Provider{azure.New(), openaicodex.New(), googlevertex.New()} {
		ms := ai.NewModels()
		if err := ms.SetProvider(p); err != nil {
			t.Fatal(err)
		}
		for _, m := range p.Models {
			if m.API == "openai-completions" {
				continue
			}
			t.Setenv("AZURE_OPENAI_DEPLOYMENT_NAME_MAP", m.ID+"=production")
			key := "test"
			if p.ID == "openai-codex" {
				key = "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"acct"}}`)) + ".x"
			}
			c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				var b map[string]any
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Fatal(err)
				}
				switch p.ID {
				case "azure":
					if r.URL.String() != "https://demo.openai.azure.com/openai/v1/responses?api-version=v1" || b["model"] != "production" || r.Header.Get("Api-Key") != key || r.Header.Get("Authorization") != "" {
						t.Fatal("azure routing", r.URL)
					}
				case "openai-codex":
					if r.URL.Path != "/backend-api/codex/responses" || r.Header.Get("ChatGPT-Account-Id") != "acct" || b["instructions"] != nil || b["parallel_tool_calls"] != true {
						t.Fatal("codex routing")
					}
				case "google-vertex":
					if r.URL.Host != "aiplatform.googleapis.com" || r.Header.Get("X-Goog-Api-Key") != key {
						t.Fatal("vertex routing")
					}
					return response("data: " + `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}` + "\n\n"), nil
				}
				return response("data: " + `{"type":"response.output_text.delta","delta":"ok"}` + "\n\ndata: " + `{"type":"response.completed","response":{"status":"completed"}}` + "\n\n"), nil
			})}
			got, err := ms.CompleteSimple(context.Background(), m, ai.Context{SystemPrompt: "system", Messages: []ai.Message{ai.User("hello")}}, ai.SimpleStreamOptions{StreamOptions: ai.StreamOptions{APIKey: key, HTTPClient: c}})
			if err != nil || got.Text() != "ok" || got.Model != m.ID {
				t.Fatal(p.ID, err, got.Text())
			}
			break
		}
	}
}
func TestOpenAILogin(t *testing.T) {
	for _, p := range []ai.Provider{openai.New(), openaicodex.New()} {
		ms := ai.NewModels()
		if err := ms.SetProvider(p); err != nil {
			t.Fatal(err)
		}
		in := auth.Interaction{DeviceID: "a1234567-89ab-cdef-abcd-0123456789ab", Authorize: func(_ context.Context, s string) (string, error) {
			u, _ := url.Parse(s)
			q := u.Query()
			if q.Get("code_challenge") == "" {
				t.Fatal("no PKCE")
			}
			return q.Get("redirect_uri") + "?code=x&client_id=issued&state=" + q.Get("state"), nil
		}, HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			if r.FormValue("code_verifier") == "" || p.ID == "openai" && r.FormValue("client_id") != "issued" {
				t.Fatal("bad exchange")
			}
			return response(`{"access_token":"test","refresh_token":"refresh","expires_in":3600,"id_token":"test","scope":"chatgpt.tokens.use.direct"}`), nil
		})}}
		cred, err := ms.Login(context.Background(), p.ID, auth.OAuth, in)
		if err != nil || cred.Access != "test" {
			t.Fatal(err)
		}
		in.Authorize = func(context.Context, string) (string, error) {
			return "http://localhost:1455/auth/callback?state=bad&code=x", nil
		}
		if _, err := ms.Login(context.Background(), p.ID, auth.OAuth, in); err == nil {
			t.Fatal("accepted wrong state")
		}
	}
}

func TestCodexDevice(t *testing.T) {
	notified := false
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/accounts/deviceauth/usercode":
			return response(`{"device_auth_id":"id","user_code":"login","interval":"1"}`), nil
		case "/api/accounts/deviceauth/token":
			if !notified {
				t.Fatal("missing notification")
			}
			return response(`{"authorization_code":"code","code_verifier":"verify"}`), nil
		case "/oauth/token":
			if r.FormValue("code_verifier") != "verify" {
				t.Fatal("verifier")
			}
			return response(`{"access_token":"a","refresh_token":"b","expires_in":3600}`), nil
		}
		t.Fatal(r.URL.Path)
		return nil, nil
	})}
	c, err := openaicodex.New().OAuth.Login(context.Background(), auth.Interaction{HTTPClient: client, Notify: func(ctx context.Context, d auth.DeviceCode) error { notified = d.UserCode == "login"; return nil }})
	if err != nil || c.Refresh != "b" {
		t.Fatal(err)
	}
}

func TestBedrockCredentialDiscovery(t *testing.T) {
	ctx := context.Background()
	for _, key := range []string{
		"AWS_BEARER_TOKEN_BEDROCK", "AWS_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_WEB_IDENTITY_TOKEN_FILE",
	} {
		t.Setenv(key, "")
	}
	ms := ai.NewModels()
	p := amazonbedrock.New()
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	if got, err := ms.AvailableModels(ctx); err != nil || len(got) != 0 {
		t.Fatal("Bedrock appeared anonymous", err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "example")
	if got, err := ms.CheckAuth(ctx, p.ID); err != nil || got != nil {
		t.Fatal("incomplete keys accepted", err)
	}
	t.Setenv("AWS_SECRET_ACCESS_KEY", "example")
	if got, err := ms.CheckAuth(ctx, p.ID); err != nil || got == nil || got.Source != "AWS access keys" {
		t.Fatal("missing keys", err)
	}
	t.Setenv("AWS_PROFILE", "example")
	if got, err := ms.CheckAuth(ctx, p.ID); err != nil || got == nil || got.Source != "AWS_PROFILE" {
		t.Fatal("missing profile", err)
	}
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "token")
	if c, err := ms.ResolveAuth(ctx, p.ID); err != nil || c.APIKey != "token" {
		t.Fatal("missing bearer", err)
	}
}

func TestVertexCredentialDiscovery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "adc.json")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("GCLOUD_PROJECT", "project")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "us-central1")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", path)
	t.Setenv("GOOGLE_CLOUD_API_KEY", "<authenticated>")
	p := googlevertex.New()
	ms := ai.NewModels()
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	if got, err := ms.CheckAuth(ctx, p.ID); err != nil || got != nil {
		t.Fatal("missing file counted as ADC", err)
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	// A configuration check need not parse secrets or issue a token request.
	if got, err := ms.AvailableModels(ctx); err != nil || len(got) != len(p.Models) {
		t.Fatal("expected configured ADC", err)
	}
	data := []byte(`{"type":"authorized_user","client_id":"test","client_secret":"test","refresh_token":"refresh"}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		switch r.URL.Host {
		case "oauth2.googleapis.com":
			if r.FormValue("refresh_token") != "refresh" {
				t.Fatal("missing refresh token")
			}
			return oauthResponse(200, `{"access_token":"adc","token_type":"Bearer","expires_in":3600}`), nil
		case "us-central1-aiplatform.googleapis.com":
			if r.Header.Get("Authorization") != "Bearer adc" || r.Header.Get("X-Goog-Api-Key") != "" || !strings.HasPrefix(r.URL.Path, "/v1/projects/project/locations/us-central1/publishers/google/") {
				t.Fatal("bad ADC routing")
			}
			return response("data: " + `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}` + "\n\n"), nil
		}
		t.Fatal("unexpected request")
		return nil, nil
	})}
	in := ai.Context{Messages: []ai.Message{ai.User("hello")}}
	for i, key := range []string{"", "<authenticated>", "gcp-vertex-credentials"} {
		x := ai.StreamOptions{HTTPClient: client, APIKey: key}
		stream := ms.Stream(ctx, p.Models[0], in, x)
		if calls != 2*i {
			t.Fatal("eager token exchange")
		}
		got, err := stream.Result()
		if err != nil || got.Text() != "ok" || calls != 2*i+2 {
			t.Fatal("ADC request failed", err, calls)
		}
	}
}
