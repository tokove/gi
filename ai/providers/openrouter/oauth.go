package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai/auth"
)

// Login exchanges a single authorization code for a permanent OpenRouter
// key. callbackBase is an HTTPS or loopback URL owned by the host. Register
// a handler for its subtree since each login appends a random path segment.
// authorize must respect ctx, present the sign-in URL, and return the full
// redirect URL. It may also accept a manually pasted redirect. The host
// decides whether to save the result in its credential store.
func Login(ctx context.Context, client *http.Client, callbackBase string, authorize func(context.Context, string) (string, error)) (auth.Credential, error) {
	if err := ctx.Err(); err != nil {
		return auth.Credential{}, err
	}
	base, err := url.Parse(callbackBase)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || authorize == nil {
		return auth.Credential{}, errors.New("openrouter: invalid login configuration")
	}
	loopback := base.Hostname() == "127.0.0.1" || base.Hostname() == "localhost" || base.Hostname() == "::1"
	if base.Scheme != "https" && !(base.Scheme == "http" && loopback) {
		return auth.Credential{}, errors.New("openrouter: expected HTTPS or loopback callback")
	}
	// OpenRouter does not echo state. Bind the redirect to this login via
	// an independent random path, and retain the PKCE verifier locally.
	callback := base.JoinPath(oauth2.GenerateVerifier())
	verifier := oauth2.GenerateVerifier()
	params := url.Values{
		"callback_url":          {callback.String()},
		"code_challenge":        {oauth2.S256ChallengeFromVerifier(verifier)},
		"code_challenge_method": {"S256"},
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	result, err := authorize(ctx, "https://openrouter.ai/auth?"+params.Encode())
	if err != nil {
		return auth.Credential{}, err
	}
	if err := ctx.Err(); err != nil {
		return auth.Credential{}, err
	}
	redirect, err := url.Parse(strings.TrimSpace(result))
	if err != nil || redirect.Scheme != callback.Scheme || redirect.Host != callback.Host ||
		redirect.EscapedPath() != callback.EscapedPath() || redirect.User != nil || redirect.Fragment != "" {
		return auth.Credential{}, errors.New("openrouter: unexpected callback")
	}
	query, err := url.ParseQuery(redirect.RawQuery)
	if err != nil || query.Has("error") || len(query["code"]) != 1 || query.Get("code") == "" {
		return auth.Credential{}, errors.New("openrouter: missing or invalid authorization code")
	}

	body, err := json.Marshal(map[string]string{
		"code":                  query.Get("code"),
		"code_verifier":         verifier,
		"code_challenge_method": "S256",
	})
	if err != nil {
		return auth.Credential{}, err
	}
	exchangeCtx, cancelExchange := context.WithTimeout(ctx, 30*time.Second)
	defer cancelExchange()
	req, err := http.NewRequestWithContext(exchangeCtx, http.MethodPost, "https://openrouter.ai/api/v1/auth/keys", bytes.NewReader(body))
	if err != nil {
		return auth.Credential{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	var response struct{ Key string }
	if err := requestJSON(client, req, &response, 1<<20); err != nil {
		return auth.Credential{}, err
	}
	if response.Key == "" {
		return auth.Credential{}, errors.New("openrouter: no key returned")
	}
	return auth.Credential{Type: auth.OAuth, Access: response.Key}, nil
}

type statusError int

func (s statusError) Error() string { return fmt.Sprintf("openrouter: HTTP %d", s) }

// Never forward the verifier or provider credentials across redirects.
func requestJSON(client *http.Client, req *http.Request, out any, limit int64) error {
	if client == nil {
		client = http.DefaultClient
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return statusError(resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit || json.Unmarshal(data, out) != nil {
		return errors.New("openrouter: invalid JSON response")
	}
	return req.Context().Err()
}
