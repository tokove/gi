package meta

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/internal/device"
)

// OAuth enables device login for the host's Meta client ID. The identity
// token is kept as the refresh credential to mint short-lived API keys.
func OAuth(clientID string, client *http.Client) auth.OAuthProvider {
	config := oauth2.Config{
		ClientID: clientID,
		Endpoint: oauth2.Endpoint{
			DeviceAuthURL: "https://auth.meta.com/oidc/device/authorization/",
			TokenURL:      "https://auth.meta.com/oidc/device/token/",
			AuthStyle:     oauth2.AuthStyleInParams,
		},
	}
	client = device.Client(client)
	return auth.OAuthProvider{
		LoginDevice: func(ctx context.Context, notify func(context.Context, auth.DeviceCode) error) (auth.Credential, error) {
			token, err := device.Login(ctx, client, config, notify)
			if err != nil {
				return auth.Credential{}, err
			}
			return mint(ctx, client, token.AccessToken)
		},
		Refresh: func(ctx context.Context, c auth.Credential) (auth.Credential, error) {
			return mint(ctx, client, c.Refresh)
		},
		ToAuth: device.ToAuth,
	}
}

func mint(ctx context.Context, client *http.Client, identity string) (auth.Credential, error) {
	if identity == "" {
		return auth.Credential{}, errors.New("meta: missing identity token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.meta.ai/muse-code/key", strings.NewReader("{}"))
	if err != nil {
		return auth.Credential{}, err
	}
	req.Header.Set("Authorization", "Bearer "+identity)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Version", "1.0.0")
	resp, err := client.Do(req)
	if err != nil {
		return auth.Credential{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return auth.Credential{}, errors.New("meta: sign in again to renew this session")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return auth.Credential{}, errors.New("meta: API key exchange failed")
	}
	var body struct {
		Key string `json:"api_key"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body) != nil || body.Key == "" {
		return auth.Credential{}, errors.New("meta: invalid API key response")
	}
	if err := ctx.Err(); err != nil {
		return auth.Credential{}, err
	}
	return auth.Credential{
		Type:    auth.OAuth,
		Access:  body.Key,
		Refresh: identity,
		Expires: time.Now().Add(24 * time.Hour),
	}, nil
}
