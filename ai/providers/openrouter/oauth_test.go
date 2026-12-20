package openrouter_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/providers/openrouter"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestLogin(t *testing.T) {
	ctx := context.Background()
	const base = "http://127.0.0.1:9123/callback"
	var challenge string
	authorize := func(ctx context.Context, link string) (string, error) {
		u, err := url.Parse(link)
		if err != nil || u.Host != "openrouter.ai" || u.Path != "/auth" {
			t.Fatal("incorrect sign-in URL")
		}
		q := u.Query()
		challenge = q.Get("code_challenge")
		if challenge == "" || q.Get("code_challenge_method") != "S256" || q.Has("code_verifier") {
			t.Fatal("invalid PKCE parameters")
		}
		callback := q.Get("callback_url")
		if !strings.HasPrefix(callback, base+"/") {
			t.Fatal("missing random callback path")
		}
		return callback + "?code=one%2Btwo", nil
	}
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.Method != "POST" || r.URL.String() != "https://openrouter.ai/api/v1/auth/keys" {
			t.Fatal("incorrect exchange endpoint")
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["code"] != "one+two" || oauth2.S256ChallengeFromVerifier(body["code_verifier"]) != challenge {
			t.Fatal("exchange does not match authorization")
		}
		return response(200, `{"key":"permanent"}`), nil
	})}
	c, err := openrouter.Login(ctx, client, base, authorize)
	if err != nil || c.Type != auth.OAuth || !c.Expires.IsZero() {
		t.Fatal(err)
	}
	ms := ai.NewModels()
	if err := ms.SetProvider(openrouter.New()); err != nil {
		t.Fatal(err)
	}
	_, err = ms.Credentials.Modify(ctx, "openrouter", func(auth.Credential) (auth.Credential, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	got, err := ms.GetAuth(ctx, "openrouter")
	if err != nil || got.APIKey != "permanent" {
		t.Fatal("stored credential not used", err)
	}
}

func TestRejectUnrelatedCallback(t *testing.T) {
	client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected exchange")
		return nil, nil
	})}
	_, err := openrouter.Login(context.Background(), client, "https://app.example/callback", func(context.Context, string) (string, error) {
		return "https://app.example/callback/stale?code=private", nil
	})
	if err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("callback accepted or disclosed")
	}
}
