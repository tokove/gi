package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tokove/gi/ai/auth"
)

// ErrMissingCredentials indicates that a provider requires authentication
// and no usable credential was configured.
var ErrMissingCredentials = errors.New("ai: missing credentials")

// CheckAuth reports configuration, not remote validity. Missing credentials
// return nil, nil. OAuth tokens are neither refreshed nor exchanged.
func (ms *Models) CheckAuth(ctx context.Context, providerID string) (*auth.Check, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := ms.lookupProvider(providerID)
	if err != nil {
		return nil, err
	}
	return ms.checkProviderAuth(ctx, p)
}

func (ms *Models) checkProviderAuth(ctx context.Context, p Provider) (*auth.Check, error) {
	check := auth.Check{Type: auth.APIKey, Source: "provider"}
	_, err := ms.resolveProviderAuth(ctx, p, Model{}, StreamOptions{}, &check)
	if errors.Is(err, ErrMissingCredentials) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &check, nil
}

// Login obtains and saves a provider credential. Host callbacks run without
// registry or store locks. Cancellation before the store update leaves the
// old credential intact. Never log the returned credential.
func (ms *Models) Login(ctx context.Context, providerID string, kind auth.Type, in auth.Interaction) (auth.Credential, error) {
	if err := ctx.Err(); err != nil {
		return auth.Credential{}, err
	}
	p, err := ms.lookupProvider(providerID)
	if err != nil {
		return auth.Credential{}, err
	}
	if ms.Credentials == nil {
		return auth.Credential{}, errors.New("ai: missing credential store")
	}
	var c auth.Credential
	switch {
	case kind == auth.APIKey && p.APIKey != nil:
		if in.Prompt == nil {
			return auth.Credential{}, errors.New("ai: missing API key prompt")
		}
		var key string
		key, err = in.Prompt(ctx, providerID)
		c = auth.Credential{Type: kind, Key: strings.TrimSpace(key)}
	case kind == auth.OAuth && p.OAuth.ToAuth != nil && p.OAuth.Login != nil:
		c, err = p.OAuth.Login(ctx, in)
	case kind == auth.OAuth && p.OAuth.ToAuth != nil && p.OAuth.LoginDevice != nil:
		if in.Notify == nil {
			return auth.Credential{}, errors.New("ai: missing device code callback")
		}
		c, err = p.OAuth.LoginDevice(ctx, in.Notify)
	default:
		return auth.Credential{}, fmt.Errorf("ai: provider %q does not support %q login", providerID, kind)
	}
	if ctx.Err() != nil {
		return auth.Credential{}, ctx.Err()
	}
	if err != nil {
		return auth.Credential{}, err
	}
	if c.Type != kind || (kind == auth.APIKey && c.Key == "") || (kind == auth.OAuth && c.Access == "") {
		return auth.Credential{}, errors.New("ai: invalid login credential")
	}
	return ms.Credentials.Modify(ctx, providerID, func(auth.Credential) (auth.Credential, error) {
		return c, nil
	})
}

// Logout deletes the stored credential, even for an unregistered provider.
// It does not revoke remote access or clear provider defaults or environment keys.
func (ms *Models) Logout(ctx context.Context, providerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if ms.Credentials == nil {
		return errors.New("ai: missing credential store")
	}
	return ms.Credentials.Delete(ctx, providerID)
}

// ResolveAuth resolves a provider's default request credentials. A successful
// call may refresh an expiring token. Never log the returned values.
func (ms *Models) ResolveAuth(ctx context.Context, providerID string) (auth.RequestCredentials, error) {
	p, err := ms.lookupProvider(providerID)
	if err != nil {
		return auth.RequestCredentials{}, err
	}
	return ms.resolveProviderAuth(ctx, p, Model{}, StreamOptions{}, nil)
}

// AvailableModels returns a detached catalog in registration order. It checks
// credential configuration without refreshing OAuth tokens or probing a
// service. Anonymous providers are included. Callbacks run outside the lock.
func (ms *Models) AvailableModels(ctx context.Context, providerID ...string) ([]Model, error) {
	return ms.AvailableOfType(ctx, ModelTypeChat, providerID...)
}

// AllAvailable returns models of every type with configured credentials.
func (ms *Models) AllAvailable(ctx context.Context, providerID ...string) ([]Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(providerID) > 1 {
		return nil, errors.New("ai: expected at most one provider ID")
	}
	var entries []Provider
	if len(providerID) == 1 {
		p, err := ms.Provider(providerID[0])
		if err != nil {
			return nil, err
		}
		entries = []Provider{p}
	} else {
		entries = ms.Providers()
	}
	var available []Model
	for _, p := range entries {
		check, err := ms.checkProviderAuth(ctx, p)
		if err != nil {
			return nil, err
		}
		if check == nil {
			continue
		}
		available = append(available, p.Models...)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return available, nil
}

func mergeHeaders(dst, src http.Header) {
	for k, v := range src {
		dst[http.CanonicalHeaderKey(k)] = slices.Clone(v)
	}
}

func hasCredential(h http.Header) bool {
	return h.Get("Authorization") != "" || h.Get("Api-Key") != "" || h.Get("X-Api-Key") != "" || h.Get("X-Goog-Api-Key") != ""
}

func (ms *Models) resolveProviderAuth(ctx context.Context, p Provider, m Model, opts StreamOptions, check *auth.Check) (auth.RequestCredentials, error) {
	if err := ctx.Err(); err != nil {
		return auth.RequestCredentials{}, err
	}
	request := make(http.Header)
	mergeHeaders(request, opts.Headers)
	h := make(http.Header)
	mergeHeaders(h, p.Defaults.Headers)
	mergeHeaders(h, m.Headers)
	// Explicit credentials suppress inherited auth headers, even if the
	// caller switched between API-key and bearer authentication.
	if opts.APIKey != "" || hasCredential(request) {
		h.Del("Authorization")
		h.Del("X-Api-Key")
		h.Del("Api-Key")
		h.Del("X-Goog-Api-Key")
		mergeHeaders(h, request)
		return auth.RequestCredentials{APIKey: opts.APIKey, Headers: h}, nil
	}
	if hasCredential(h) || p.Defaults.APIKey != "" {
		mergeHeaders(h, request)
		return auth.RequestCredentials{APIKey: p.Defaults.APIKey, Headers: h}, nil
	}

	var stored auth.Credential
	var err error
	if ms.Credentials != nil {
		stored, err = ms.Credentials.Read(ctx, p.ID)
		if err != nil {
			return auth.RequestCredentials{}, fmt.Errorf("ai: reading credentials for %q: %w", p.ID, err)
		}
	}
	var resolved auth.RequestCredentials
	switch stored.Type {
	case auth.OAuth:
		if p.OAuth.ToAuth != nil && stored.Access != "" {
			if check != nil {
				*check = auth.Check{Type: auth.OAuth, Source: "OAuth"}
				return auth.RequestCredentials{}, ctx.Err()
			}
			resolved, err = ms.resolveOAuth(ctx, p, stored)
		}
	case auth.APIKey:
		if check != nil {
			check.Source = "store"
		}
		resolved.APIKey = stored.Key
	case "":
		if p.APIKey != nil {
			resolved.APIKey, err = p.APIKey(ctx)
		} else if p.OAuth.ToAuth == nil && p.AmbientAuth == nil {
			if check != nil {
				*check = auth.Check{Source: "anonymous"}
			}
			mergeHeaders(h, request)
			return auth.RequestCredentials{Headers: h}, nil
		}
	}
	if ctx.Err() != nil {
		return auth.RequestCredentials{}, ctx.Err()
	}
	if err != nil {
		return auth.RequestCredentials{}, fmt.Errorf("ai: resolving credentials for %q: %w", p.ID, err)
	}
	if resolved.APIKey == "" && len(resolved.Headers) == 0 {
		var source string
		if stored.Type == "" && p.AmbientAuth != nil {
			source = p.AmbientAuth()
		}
		if source == "" {
			return auth.RequestCredentials{}, fmt.Errorf("%w for %q", ErrMissingCredentials, p.ID)
		}
		if check != nil {
			check.Source = source
		}
	}
	mergeHeaders(h, resolved.Headers)
	mergeHeaders(h, request)
	return auth.RequestCredentials{APIKey: resolved.APIKey, Headers: h}, nil
}

func expiresSoon(c auth.Credential) bool {
	return !c.Expires.IsZero() && !c.Expires.After(time.Now().Add(5*time.Minute))
}

func (ms *Models) resolveOAuth(ctx context.Context, p Provider, c auth.Credential) (auth.RequestCredentials, error) {
	if expiresSoon(c) && p.OAuth.Refresh != nil {
		var err error
		c, err = ms.Credentials.Modify(ctx, p.ID, func(current auth.Credential) (auth.Credential, error) {
			if err := ctx.Err(); err != nil {
				return auth.Credential{}, err
			}
			if current.Type != auth.OAuth {
				return auth.Credential{}, ErrMissingCredentials
			}
			if !expiresSoon(current) {
				return current, nil
			}
			// Once rotation starts, save the new refresh token even when the
			// initiating model call is canceled. Bound the exchange separately.
			refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			next, err := p.OAuth.Refresh(refreshCtx, current)
			if err != nil {
				return auth.Credential{}, err
			}
			if next.Type != auth.OAuth || next.Access == "" || expired(next) {
				return auth.Credential{}, errors.New("ai: invalid OAuth refresh result")
			}
			return next, nil
		})
		if err != nil {
			return auth.RequestCredentials{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return auth.RequestCredentials{}, err
	}
	if expired(c) {
		return auth.RequestCredentials{}, ErrMissingCredentials
	}
	return p.OAuth.ToAuth(ctx, c)
}

func expired(c auth.Credential) bool {
	return !c.Expires.IsZero() && !c.Expires.After(time.Now())
}
