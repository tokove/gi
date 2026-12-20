package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/tokove/gi/ai/auth"
)

// ErrMissingCredentials indicates that a provider requires authentication
// and no usable credential was configured.
var ErrMissingCredentials = errors.New("ai: missing credentials")

// GetAuth resolves a provider's default request credentials. A successful
// call may refresh an expiring token. Never log the returned values.
func (ms *Models) GetAuth(ctx context.Context, id string) (auth.ModelAuth, error) {
	p, err := ms.provider(id)
	if err != nil {
		return auth.ModelAuth{}, err
	}
	return ms.resolveAuth(ctx, p, Model{}, StreamOptions{}, false)
}

// GetAvailable returns a detached catalog in registration order. It checks
// credential configuration without refreshing OAuth tokens or probing a
// service. Anonymous providers are included. Callbacks run outside the lock.
func (ms *Models) GetAvailable(ctx context.Context, provider ...string) ([]Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(provider) > 1 {
		return nil, errors.New("ai: expected at most one provider ID")
	}
	var entries []Provider
	if len(provider) == 1 {
		p, err := ms.GetProvider(provider[0])
		if err != nil {
			return nil, err
		}
		entries = []Provider{p}
	} else {
		entries = ms.GetProviders()
	}
	var available []Model
	for _, p := range entries {
		_, err := ms.resolveAuth(ctx, p, Model{}, StreamOptions{}, true)
		if errors.Is(err, ErrMissingCredentials) {
			continue
		}
		if err != nil {
			return nil, err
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
	return h.Get("Authorization") != "" || h.Get("X-Api-Key") != "" || h.Get("X-Goog-Api-Key") != ""
}

func (ms *Models) resolveAuth(ctx context.Context, p Provider, m Model, opts StreamOptions, check bool) (auth.ModelAuth, error) {
	if err := ctx.Err(); err != nil {
		return auth.ModelAuth{}, err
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
		h.Del("X-Goog-Api-Key")
		mergeHeaders(h, request)
		return auth.ModelAuth{APIKey: opts.APIKey, Headers: h}, nil
	}
	if hasCredential(h) || p.Defaults.APIKey != "" {
		mergeHeaders(h, request)
		return auth.ModelAuth{APIKey: p.Defaults.APIKey, Headers: h}, nil
	}

	var stored auth.Credential
	var err error
	if ms.Credentials != nil {
		stored, err = ms.Credentials.Read(ctx, p.ID)
		if err != nil {
			return auth.ModelAuth{}, fmt.Errorf("ai: reading credentials for %q: %w", p.ID, err)
		}
	}
	var resolved auth.ModelAuth
	switch stored.Type {
	case auth.OAuth:
		if p.OAuth.ToAuth != nil && stored.Access != "" {
			if check {
				return auth.ModelAuth{}, ctx.Err()
			}
			resolved, err = ms.resolveOAuth(ctx, p, stored)
		}
	case auth.APIKey:
		resolved.APIKey = stored.Key
	case "":
		if p.APIKey != nil {
			resolved.APIKey, err = p.APIKey(ctx)
		} else if p.OAuth.ToAuth == nil {
			mergeHeaders(h, request)
			return auth.ModelAuth{Headers: h}, nil
		}
	}
	if ctx.Err() != nil {
		return auth.ModelAuth{}, ctx.Err()
	}
	if err != nil {
		return auth.ModelAuth{}, fmt.Errorf("ai: resolving credentials for %q: %w", p.ID, err)
	}
	if resolved.APIKey == "" && len(resolved.Headers) == 0 {
		return auth.ModelAuth{}, fmt.Errorf("%w for %q", ErrMissingCredentials, p.ID)
	}
	mergeHeaders(h, resolved.Headers)
	mergeHeaders(h, request)
	return auth.ModelAuth{APIKey: resolved.APIKey, Headers: h}, nil
}

func expiresSoon(c auth.Credential) bool {
	return !c.Expires.IsZero() && !c.Expires.After(time.Now().Add(5*time.Minute))
}

func (ms *Models) resolveOAuth(ctx context.Context, p Provider, c auth.Credential) (auth.ModelAuth, error) {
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
			return auth.ModelAuth{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return auth.ModelAuth{}, err
	}
	if expired(c) {
		return auth.ModelAuth{}, ErrMissingCredentials
	}
	return p.OAuth.ToAuth(ctx, c)
}

func expired(c auth.Credential) bool {
	return !c.Expires.IsZero() && !c.Expires.After(time.Now())
}
