package radius

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/internal/device"
	"github.com/tokove/gi/ai/internal/oauth"
)

const gateway = "https://radius.pi.dev"

// OAuth configures Radius login and refresh with the host's HTTP client.
// Authorize selects browser login. Supply Notify alone for device login.
// The optional CallbackBaseURL is a loopback HTTP origin including a port.
func OAuth(client *http.Client) auth.OAuthProvider {
	client = device.Client(client)
	config := oauth2.Config{
		ClientID: "pi-gateway", Scopes: []string{"gateway", "offline_access"},
		Endpoint: oauth2.Endpoint{
			DeviceAuthURL: gateway + "/v1/oauth/device",
			TokenURL:      gateway + "/v1/oauth/token",
			AuthStyle:     oauth2.AuthStyleInParams,
		},
	}
	return auth.OAuthProvider{
		Login: func(ctx context.Context, in auth.Interaction) (auth.Credential, error) {
			c := client
			if in.HTTPClient != nil {
				c = device.Client(in.HTTPClient)
			}
			if in.Authorize == nil {
				token, err := device.Login(ctx, c, config, in.Notify)
				if err != nil {
					return auth.Credential{}, err
				}
				return credential(token)
			}
			return browser(ctx, c, config, in)
		},
		Refresh: func(ctx context.Context, current auth.Credential) (auth.Credential, error) {
			if current.Gateway != "" && current.Gateway != gateway || current.Refresh == "" {
				return auth.Credential{}, errors.New("radius: invalid refresh credential")
			}
			ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
			token, err := config.TokenSource(ctx, &oauth2.Token{RefreshToken: current.Refresh}).Token()
			if err != nil {
				if ctx.Err() != nil {
					return auth.Credential{}, ctx.Err()
				}
				return auth.Credential{}, errors.New("radius: OAuth refresh failed")
			}
			return credential(token)
		},
		ToAuth: func(ctx context.Context, c auth.Credential) (auth.RequestCredentials, error) {
			if c.Gateway != "" && c.Gateway != gateway {
				return auth.RequestCredentials{}, errors.New("radius: credential belongs to another gateway")
			}
			return device.ToAuth(ctx, c)
		},
	}
}

func credential(token *oauth2.Token) (auth.Credential, error) {
	if token.AccessToken == "" || token.RefreshToken == "" || token.Expiry.IsZero() {
		return auth.Credential{}, errors.New("radius: incomplete OAuth grant")
	}
	return auth.Credential{
		Type: auth.OAuth, Access: token.AccessToken, Refresh: token.RefreshToken,
		Expires: token.Expiry.Add(-time.Minute), Gateway: gateway,
	}, nil
}

func browser(ctx context.Context, c *http.Client, cfg oauth2.Config, in auth.Interaction) (auth.Credential, error) {
	base := in.CallbackBaseURL
	if base == "" {
		base = "http://127.0.0.1:1456"
	}
	redirect, err := oauth.Loopback(base, "/oauth/callback")
	if err != nil {
		return auth.Credential{}, err
	}
	cfg.RedirectURL = redirect
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gateway+"/v1/oauth", nil)
	if err != nil {
		return auth.Credential{}, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return auth.Credential{}, err
	}
	var info struct{ AuthorizationEndpoint string }
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&info)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || err != nil {
		return auth.Credential{}, errors.New("radius: OAuth discovery failed")
	}
	u, err := url.Parse(info.AuthorizationEndpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return auth.Credential{}, errors.New("radius: invalid authorization endpoint")
	}
	// Discovery selects only the browser destination. The exchange always
	// goes to the fixed gateway, even if discovery advertises a token URL.
	u.RawQuery = ""
	u.ForceQuery = false
	cfg.Endpoint.AuthURL = u.String()
	verifier := oauth2.GenerateVerifier()
	code, err := oauth.Authorize(ctx, in, cfg, verifier, oauth2.SetAuthURLParam("handoff", "url"))
	if err != nil {
		return auth.Credential{}, err
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, c)
	token, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		if ctx.Err() != nil {
			return auth.Credential{}, ctx.Err()
		}
		return auth.Credential{}, errors.New("radius: OAuth exchange failed")
	}
	return credential(token)
}
