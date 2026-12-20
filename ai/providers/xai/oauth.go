package xai

import (
	"context"
	"errors"
	"net/http"
	"time"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/internal/device"
)

// OAuth enables device login and token refresh for the host's xAI client ID.
// The caller owns the HTTP transport and must keep it safe for concurrent use.
func OAuth(clientID string, client *http.Client) auth.OAuthProvider {
	config := oauth2.Config{
		ClientID: clientID,
		Endpoint: oauth2.Endpoint{
			DeviceAuthURL: "https://auth.x.ai/oauth2/device/code",
			TokenURL:      "https://auth.x.ai/oauth2/token",
			AuthStyle:     oauth2.AuthStyleInParams,
		},
		Scopes: []string{"openid", "profile", "email", "offline_access", "grok-cli:access", "api:access"},
	}
	client = device.Client(client)
	return auth.OAuthProvider{
		LoginDevice: func(ctx context.Context, notify func(context.Context, auth.DeviceCode) error) (auth.Credential, error) {
			token, err := device.Login(ctx, client, config, notify)
			if err != nil {
				return auth.Credential{}, err
			}
			return credential(token)
		},
		Refresh: func(ctx context.Context, c auth.Credential) (auth.Credential, error) {
			if clientID == "" || c.Refresh == "" {
				return auth.Credential{}, errors.New("xai: missing client ID or refresh token")
			}
			ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
			old := &oauth2.Token{RefreshToken: c.Refresh}
			token, err := config.TokenSource(ctx, old).Token()
			if err != nil {
				if ctx.Err() != nil {
					return auth.Credential{}, ctx.Err()
				}
				return auth.Credential{}, errors.New("xai: token refresh failed")
			}
			if token.RefreshToken == "" {
				token.RefreshToken = c.Refresh
			}
			return credential(token)
		},
		ToAuth: device.ToAuth,
	}
}

func credential(token *oauth2.Token) (auth.Credential, error) {
	if token.AccessToken == "" || token.RefreshToken == "" {
		return auth.Credential{}, errors.New("xai: incomplete OAuth response")
	}
	expiry := token.Expiry
	if expiry.IsZero() {
		expiry = time.Now().Add(time.Hour)
	}
	return auth.Credential{Type: auth.OAuth, Access: token.AccessToken, Refresh: token.RefreshToken, Expires: expiry}, nil
}
