// Package auth defines provider credentials owned by the host application.
package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"
)

type Type string

const (
	APIKey Type = "api_key"
	OAuth  Type = "oauth"
)

// Check identifies the configured credential without revealing its value.
// Anonymous providers have an empty Type.
type Check struct {
	Type   Type
	Source string
}

// Interaction supplies host callbacks for one login. Prompt receives the
// provider ID and returns a secret key. Notify presents a device code.
// Authorize receives a browser sign-in URL and returns the full redirect.
// Supply only the callbacks needed by the provider. Each must honor ctx.
type Interaction struct {
	// DeviceID is a stable installation UUID for direct ChatGPT login.
	DeviceID        string
	Prompt          func(ctx context.Context, providerID string) (string, error)
	Notify          func(ctx context.Context, code DeviceCode) error
	Authorize       func(ctx context.Context, authURL string) (redirectURL string, err error)
	CallbackBaseURL string
	HTTPClient      *http.Client
}

// Credential is a value snapshot. Never log it. OAuth access tokens with
// zero Expires do not expire. Key is only used for APIKey credentials.
type Credential struct {
	// ClientID is the public client issued at registration, when applicable.
	ClientID string
	// Gateway binds a Radius token to the issuing origin.
	Gateway string
	// DPoPKey is the base64-encoded private key bound to a Google AI Ultra
	// refresh token. Protect it and DPoPNonce like the refresh token.
	DPoPKey, DPoPNonce string
	Type               Type
	Key                string
	Access, Refresh    string
	Expires            time.Time
}

// CredentialInfo identifies a configured provider without exposing secrets.
type CredentialInfo struct {
	ProviderID string
	Type       Type
}

// CredentialStore holds one credential per provider. Implementations must be
// safe for concurrent callers. A missing entry reads as the zero value.
// Modify serializes read, update and commit with other writes for the same
// provider. It honors cancellation while waiting. Once update starts, commit
// a successful result even if the caller cancels during token rotation.
// Returning an error leaves the old value unchanged.
type CredentialStore interface {
	Read(ctx context.Context, providerID string) (Credential, error)
	List(ctx context.Context) ([]CredentialInfo, error)
	Modify(ctx context.Context, providerID string, update func(Credential) (Credential, error)) (Credential, error)
	Delete(ctx context.Context, providerID string) error
}

// MemoryCredentialStore is ready to use at its zero value.
// Do not copy it after first use.
type MemoryCredentialStore struct {
	mu      sync.RWMutex
	values  map[string]Credential
	writers map[string]chan struct{}
}

func (s *MemoryCredentialStore) Read(ctx context.Context, providerID string) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.values[providerID], nil
}

func (s *MemoryCredentialStore) List(ctx context.Context) ([]CredentialInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.values))
	for id := range s.values {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]CredentialInfo, 0, len(ids))
	for _, id := range ids {
		out = append(out, CredentialInfo{ProviderID: id, Type: s.values[id].Type})
	}
	return out, nil
}

// acquire reserves one provider until release. The global lock is never
// held across a host callback or a wait for another writer.
func (s *MemoryCredentialStore) acquire(ctx context.Context, providerID string) (func(), error) {
	if providerID == "" {
		return nil, errors.New("auth: empty provider ID")
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if done := s.writers[providerID]; done != nil {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-done:
				continue
			}
		}
		if s.writers == nil {
			s.writers = make(map[string]chan struct{})
			s.values = make(map[string]Credential)
		}
		done := make(chan struct{})
		s.writers[providerID] = done
		s.mu.Unlock()
		return func() {
			s.mu.Lock()
			delete(s.writers, providerID)
			close(done)
			s.mu.Unlock()
		}, nil
	}
}

// Modify calls update at most once. The callback must not write the same
// provider recursively. It may read the store or update other providers.
func (s *MemoryCredentialStore) Modify(ctx context.Context, providerID string, update func(Credential) (Credential, error)) (Credential, error) {
	release, err := s.acquire(ctx, providerID)
	if err != nil {
		return Credential{}, err
	}
	defer release()
	current, err := s.Read(ctx, providerID)
	if err != nil {
		return Credential{}, err
	}
	next, err := update(current)
	if err != nil {
		return Credential{}, err
	}
	if !((next.Type == APIKey && next.Key != "") || (next.Type == OAuth && next.Access != "")) {
		return Credential{}, errors.New("auth: invalid credential")
	}
	s.mu.Lock()
	s.values[providerID] = next
	s.mu.Unlock()
	return next, nil
}

func (s *MemoryCredentialStore) Delete(ctx context.Context, providerID string) error {
	release, err := s.acquire(ctx, providerID)
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	delete(s.values, providerID)
	s.mu.Unlock()
	return nil
}

// RequestCredentials contains resolved request credentials. Do not log or persist it.
type RequestCredentials struct {
	APIKey  string
	Headers http.Header
}

// DeviceCode contains the user-facing part of a device login. Present the
// code and URL only to the user initiating the login. Do not log them.
type DeviceCode struct {
	UserCode        string
	VerificationURI string
	Expires         time.Time
}

// OAuthProvider adapts the service's token format to a model request.
// Functions are called concurrently and must respect their contexts.
// Refresh may be nil for permanent access tokens.
type OAuthProvider struct {
	// Login handles an interactive sign-in. Models.Login falls back to
	// LoginDevice for providers using the device authorization flow.
	Login func(ctx context.Context, in Interaction) (Credential, error)
	// LoginDevice is optional. The host presents the code, then saves the
	// returned credential via CredentialStore.Modify.
	LoginDevice func(ctx context.Context, notify func(context.Context, DeviceCode) error) (Credential, error)
	Refresh     func(ctx context.Context, current Credential) (Credential, error)
	ToAuth      func(ctx context.Context, cred Credential) (RequestCredentials, error)
}
