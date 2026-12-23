// Package device shares OAuth device authorization across providers.
package device

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai/auth"
)

// Client bounds each request and prevents redirecting credentials.
func Client(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	c := *client
	if c.Timeout <= 0 || c.Timeout > 30*time.Second {
		c.Timeout = 30 * time.Second
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func Login(ctx context.Context, client *http.Client, config oauth2.Config, notify func(context.Context, auth.DeviceCode) error) (*oauth2.Token, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if config.ClientID == "" || notify == nil {
		return nil, errors.New("ai: missing OAuth client ID or device code callback")
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
	code, err := config.DeviceAuth(ctx)
	if err != nil {
		return nil, failure(ctx, "ai: device authorization failed")
	}
	target := code.VerificationURIComplete
	if target == "" {
		target = code.VerificationURI
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("ai: invalid device verification URL")
	}
	if code.DeviceCode == "" || code.UserCode == "" || code.Interval < 0 || code.Interval > int64((1<<63-1)/time.Second) {
		return nil, errors.New("ai: invalid device authorization response")
	}
	if code.Expiry.IsZero() {
		code.Expiry = time.Now().Add(15 * time.Minute)
	}
	ctx, cancel := context.WithDeadline(ctx, code.Expiry)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info := auth.DeviceCode{UserCode: code.UserCode, VerificationURI: target, Expires: code.Expiry}
	if err := notify(ctx, info); err != nil {
		return nil, err
	}
	// The scopes were sent during authorization, not during polling.
	config.Scopes = nil
	token, err := config.DeviceAccessToken(ctx, code)
	if err != nil {
		return nil, failure(ctx, "ai: device token exchange failed")
	}
	return token, nil
}

// The OAuth library can include raw response bodies in errors.
func failure(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New(message)
}

func ToAuth(ctx context.Context, c auth.Credential) (auth.RequestCredentials, error) {
	return auth.RequestCredentials{APIKey: c.Access}, ctx.Err()
}
