package ai_test

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/auth"
)

func saveCredential(t *testing.T, ms *ai.Models, providerID string, c auth.Credential) {
	t.Helper()
	_, err := ms.Credentials.Modify(context.Background(), providerID, func(auth.Credential) (auth.Credential, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
}

func TestModelsLogin(t *testing.T) {
	ctx := context.Background()
	ms := ai.NewModels()
	p := ai.Provider{ID: "p", API: streamBinding(fakeStream("ok")), APIKey: func(context.Context) (string, error) { return "", nil }}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	if check, err := ms.CheckAuth(ctx, "p"); err != nil || check != nil {
		t.Fatal(check, err)
	}
	prompt := auth.Interaction{Prompt: func(ctx context.Context, id string) (string, error) {
		if id != "p" {
			t.Fatal(id)
		}
		return " test ", nil
	}}
	if _, err := ms.Login(ctx, "p", auth.APIKey, prompt); err != nil {
		t.Fatal(err)
	}
	if check, err := ms.CheckAuth(ctx, "p"); err != nil || check == nil || check.Type != auth.APIKey || check.Source != "store" {
		t.Fatal(check, err)
	}
	if _, err := ms.Login(ctx, "p", auth.OAuth, auth.Interaction{}); err == nil {
		t.Fatal("unsupported login")
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if _, err := ms.Login(cancelCtx, "p", auth.APIKey, auth.Interaction{Prompt: func(context.Context, string) (string, error) { cancel(); return "replacement", nil }}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got, err := ms.ResolveAuth(ctx, "p"); err != nil || got.APIKey != "test" {
		t.Fatal("stored key changed", err)
	}
	if err := ms.Logout(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if check, err := ms.CheckAuth(ctx, "p"); err != nil || check != nil {
		t.Fatal(check, err)
	}
}

func TestModelsDeviceLogin(t *testing.T) {
	ctx := context.Background()
	ms := ai.NewModels()
	p := ai.Provider{ID: "device", API: streamBinding(fakeStream("ok"))}
	p.OAuth = auth.OAuthProvider{
		LoginDevice: func(ctx context.Context, notify func(context.Context, auth.DeviceCode) error) (auth.Credential, error) {
			return auth.Credential{Type: auth.OAuth, Access: "expired", Expires: time.Unix(1, 0)}, notify(ctx, auth.DeviceCode{UserCode: "test"})
		},
		Refresh: func(context.Context, auth.Credential) (auth.Credential, error) {
			t.Fatal("check refreshed token")
			return auth.Credential{}, nil
		},
		ToAuth: func(context.Context, auth.Credential) (auth.RequestCredentials, error) {
			t.Fatal("check exchanged token")
			return auth.RequestCredentials{}, nil
		},
	}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	notified := false
	_, err := ms.Login(ctx, p.ID, auth.OAuth, auth.Interaction{Notify: func(_ context.Context, c auth.DeviceCode) error { notified = c.UserCode == "test"; return nil }})
	if err != nil || !notified {
		t.Fatal(err)
	}
	if check, err := ms.CheckAuth(ctx, p.ID); err != nil || check == nil || check.Type != auth.OAuth {
		t.Fatal(check, err)
	}
}

func TestAvailableModels(t *testing.T) {
	ctx := context.Background()
	ms := ai.NewModels()
	p := ai.Provider{
		ID:     "p",
		API:    streamBinding(fakeStream("ok")),
		Models: []ai.Model{{ID: "m", API: "a"}},
		APIKey: func(context.Context) (string, error) { return "", nil },
	}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	if _, err := ms.ResolveAuth(ctx, "p"); !errors.Is(err, ai.ErrMissingCredentials) {
		t.Fatal(err)
	}
	available, err := ms.AvailableModels(ctx)
	if err != nil || len(available) != 0 {
		t.Fatal(available, err)
	}
	saveCredential(t, ms, "p", auth.Credential{Type: auth.APIKey, Key: "saved"})
	got, err := ms.ResolveAuth(ctx, "p")
	if err != nil || got.APIKey != "saved" {
		t.Fatal("missing stored key", err)
	}
	available, err = ms.AvailableModels(ctx, "p")
	if err != nil || len(available) != 1 {
		t.Fatal(available, err)
	}
	other := ai.NewModels()
	if err := other.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	if _, err := other.ResolveAuth(ctx, "p"); !errors.Is(err, ai.ErrMissingCredentials) {
		t.Fatal("shared credential", err)
	}
}

func TestExplicitCredentials(t *testing.T) {
	ms := ai.NewModels()
	ctx := context.Background()
	model := ai.Model{Provider: "p", API: "a", ID: "m", Headers: http.Header{"X-Api-Key": {"inherited"}}}
	var seen ai.StreamOptions
	p := ai.Provider{
		ID:       "p",
		Defaults: ai.StreamOptions{APIKey: "default"},
		API: streamBinding(func(ctx context.Context, m ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
			seen = opts.StreamOptions
			return fakeStream("ok")(ctx, m, in, opts)
		}),
	}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	opts := ai.StreamOptions{Headers: http.Header{"authorization": {"Bearer explicit"}}}
	if _, err := ms.Complete(ctx, model, ai.Context{}, opts); err != nil {
		t.Fatal(err)
	}
	if seen.APIKey != "" || seen.Headers.Get("X-Api-Key") != "" || seen.Headers.Get("Authorization") != "Bearer explicit" {
		t.Fatal("request header did not replace inherited credentials")
	}
	if _, err := ms.Complete(ctx, model, ai.Context{}, ai.StreamOptions{APIKey: "explicit"}); err != nil {
		t.Fatal(err)
	}
	if seen.APIKey != "explicit" || seen.Headers.Get("X-Api-Key") != "" {
		t.Fatal("inherited credential shadowed explicit key")
	}
}

func TestOAuthRefresh(t *testing.T) {
	ms := ai.NewModels()
	ctx := context.Background()
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	p := ai.Provider{
		ID: "p", API: streamBinding(fakeStream("ok")),
		Models: []ai.Model{{ID: "m", API: "a"}},
		OAuth: auth.OAuthProvider{
			Refresh: func(ctx context.Context, c auth.Credential) (auth.Credential, error) {
				if calls.Add(1) == 1 {
					close(entered)
				}
				select {
				case <-ctx.Done():
					return auth.Credential{}, ctx.Err()
				case <-release:
				}
				c.Access = "new"
				c.Refresh = "rotated"
				c.Expires = time.Now().Add(time.Hour)
				return c, nil
			},
			ToAuth: func(ctx context.Context, c auth.Credential) (auth.RequestCredentials, error) {
				return auth.RequestCredentials{APIKey: c.Access}, nil
			},
		},
	}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	saveCredential(t, ms, "p", auth.Credential{Type: auth.OAuth, Access: "old", Expires: time.Now().Add(time.Minute)})
	if available, err := ms.AvailableModels(ctx); err != nil || len(available) != 1 || calls.Load() != 0 {
		t.Fatal("listing triggered refresh", err)
	}

	first, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := ms.ResolveAuth(first, "p"); result <- err }()
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("no refresh: %v", err)
	}
	cancel()
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := ms.ResolveAuth(ctx, "p")
			if err != nil || got.APIKey != "new" {
				t.Error("incorrect refreshed token", err)
			}
		}()
	}
	close(release)
	wg.Wait()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	stored, err := ms.Credentials.Read(ctx, "p")
	if err != nil || stored.Refresh != "rotated" || calls.Load() != 1 {
		t.Fatal("unexpected token rotation count", calls.Load(), err)
	}
}
