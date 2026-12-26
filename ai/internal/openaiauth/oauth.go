// Package openaiauth implements the distinct ChatGPT and Codex OAuth grants.
package openaiauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tokove/gi/ai/auth"
	"golang.org/x/oauth2"
)

const (
	issuer      = "https://auth.openai.com"
	resource    = "https://api.openai.com/v1"
	direct      = "chatgpt.tokens.use.direct"
	codexClient = "app_EMoamEEZ73f0CkXaXp7hrann"
)

var deviceID = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

type grant struct{ client, base, redirect string }

// Codex selects browser sign-in when Authorize is provided, otherwise device login.
func Codex() auth.OAuthProvider {
	return grant{codexClient, issuer + "/oauth", "http://localhost:1455/auth/callback"}.provider()
}

// ChatGPT uses OpenAI's per-installation public client registration.
func ChatGPT() auth.OAuthProvider {
	return grant{"dynamic_agent_client", issuer + "/api/accounts", "http://127.0.0.1:1455/auth/callback"}.provider()
}

func (g grant) provider() auth.OAuthProvider {
	return auth.OAuthProvider{
		Login: g.login,
		Refresh: func(ctx context.Context, c auth.Credential) (auth.Credential, error) {
			id := g.client
			if id != codexClient {
				id = c.ClientID
			}
			if id == "" || c.Refresh == "" {
				return auth.Credential{}, errors.New("openai: incomplete refresh credentials")
			}
			return g.exchange(ctx, nil, url.Values{"client_id": {id}, "grant_type": {"refresh_token"}, "refresh_token": {c.Refresh}})
		},
		ToAuth: func(ctx context.Context, c auth.Credential) (auth.RequestCredentials, error) {
			return auth.RequestCredentials{APIKey: c.Access}, ctx.Err()
		},
	}
}
func (g grant) login(ctx context.Context, in auth.Interaction) (auth.Credential, error) {
	if in.Authorize == nil {
		if g.client == codexClient && in.Notify != nil {
			return g.device(ctx, in)
		}
		return auth.Credential{}, errors.New("openai: missing authorization callback")
	}
	state, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	q := url.Values{"client_id": {g.client}, "redirect_uri": {g.redirect}, "response_type": {"code"}, "state": {state}, "code_challenge": {oauth2.S256ChallengeFromVerifier(verifier)}, "code_challenge_method": {"S256"}, "scope": {"openid profile email offline_access"}}
	if g.client == codexClient {
		q.Set("originator", "gi")
		q.Set("id_token_add_organizations", "true")
		q.Set("codex_cli_simplified_flow", "true")
	} else {
		if !deviceID.MatchString(in.DeviceID) {
			return auth.Credential{}, errors.New("openai: expected installation UUID")
		}
		q.Set("ext_agent_host_id", "urn:uuid:"+strings.ToLower(in.DeviceID))
		q.Set("agent_name_hint", "gi")
		q.Set("nonce", oauth2.GenerateVerifier())
		q.Set("resource", resource)
		q.Set("scope", q.Get("scope")+" resource.invoke "+direct)
	}
	raw, err := in.Authorize(ctx, g.base+"/authorize?"+q.Encode())
	if err != nil {
		return auth.Credential{}, err
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme+"://"+u.Host+u.EscapedPath() != g.redirect || u.Query().Get("state") != state || u.Query().Get("code") == "" || u.Query().Has("error") {
		return auth.Credential{}, errors.New("openai: invalid OAuth callback")
	}
	id := g.client
	if id != codexClient {
		id = strings.TrimSpace(u.Query().Get("client_id"))
		if id == "" || id == g.client {
			return auth.Credential{}, errors.New("openai: missing issued client ID")
		}
	}
	return g.exchange(ctx, in.HTTPClient, url.Values{"client_id": {id}, "grant_type": {"authorization_code"}, "code": {u.Query().Get("code")}, "redirect_uri": {g.redirect}, "code_verifier": {verifier}})
}

func post(ctx context.Context, c *http.Client, endpoint, mime string, body io.Reader, result any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", mime)
	if c == nil {
		c = http.DefaultClient
	}
	client := *c
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		return r.StatusCode, fmt.Errorf("openai: OAuth HTTP %d", r.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(result) != nil {
		return r.StatusCode, errors.New("openai: invalid OAuth response")
	}
	return r.StatusCode, nil
}
func (g grant) exchange(ctx context.Context, c *http.Client, v url.Values) (auth.Credential, error) {
	endpoint := g.base + "/token"
	if g.client != codexClient {
		endpoint = g.base + "/oauth/token"
		v.Set("resource", resource)
	}
	var r struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int    `json:"expires_in"`
		ID      string `json:"id_token"`
		Scope   string
	}
	_, err := post(ctx, c, endpoint, "application/x-www-form-urlencoded", strings.NewReader(v.Encode()), &r)
	if err != nil {
		return auth.Credential{}, err
	}
	if r.Access == "" || r.Refresh == "" || r.Expires <= 0 {
		return auth.Credential{}, errors.New("openai: incomplete OAuth grant")
	}
	if g.client != codexClient && (!slices.Contains(strings.Fields(r.Scope), direct) || v.Get("grant_type") == "authorization_code" && r.ID == "") {
		return auth.Credential{}, errors.New("openai: incomplete direct token grant")
	}
	return auth.Credential{Type: auth.OAuth, Access: r.Access, Refresh: r.Refresh, Expires: time.Now().Add(time.Duration(r.Expires) * time.Second), ClientID: v.Get("client_id")}, nil
}
func (g grant) device(ctx context.Context, in auth.Interaction) (auth.Credential, error) {
	const base = issuer + "/api/accounts/deviceauth/"
	var d struct {
		ID       string `json:"device_auth_id"`
		Code     string `json:"user_code"`
		Interval json.Number
	}
	_, err := post(ctx, in.HTTPClient, base+"usercode", "application/json", strings.NewReader(`{"client_id":"`+g.client+`"}`), &d)
	if err != nil {
		return auth.Credential{}, err
	}
	seconds, err := strconv.Atoi(string(d.Interval))
	if err != nil || seconds < 0 || seconds > 900 || d.ID == "" || d.Code == "" {
		return auth.Credential{}, errors.New("codex: invalid device response")
	}
	until := time.Now().Add(15 * time.Minute)
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	if err := in.Notify(ctx, auth.DeviceCode{UserCode: d.Code, VerificationURI: issuer + "/codex/device", Expires: until}); err != nil {
		return auth.Credential{}, err
	}
	payload, _ := json.Marshal(map[string]string{"device_auth_id": d.ID, "user_code": d.Code})
	for {
		var r struct {
			Code     string `json:"authorization_code"`
			Verifier string `json:"code_verifier"`
		}
		status, err := post(ctx, in.HTTPClient, base+"token", "application/json", bytes.NewReader(payload), &r)
		if err == nil {
			if r.Code == "" || r.Verifier == "" {
				return auth.Credential{}, errors.New("codex: missing device grant")
			}
			return g.exchange(ctx, in.HTTPClient, url.Values{"grant_type": {"authorization_code"}, "client_id": {g.client}, "code": {r.Code}, "code_verifier": {r.Verifier}, "redirect_uri": {issuer + "/deviceauth/callback"}})
		}
		if status != 403 && status != 404 {
			return auth.Credential{}, err
		}
		timer := time.NewTimer(time.Duration(max(1, seconds)) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return auth.Credential{}, ctx.Err()
		case <-timer.C:
		}
	}
}
