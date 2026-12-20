package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/tokove/gi/ai/auth"
)

func TestCredentialStore(t *testing.T) {
	var store auth.InMemoryCredentialStore
	ctx := context.Background()
	save := func(auth.Credential) (auth.Credential, error) {
		return auth.Credential{Type: auth.APIKey, Key: "secret"}, nil
	}
	if _, err := store.Modify(ctx, "a", save); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("failed")
	_, err := store.Modify(ctx, "a", func(current auth.Credential) (auth.Credential, error) {
		if current.Key != "secret" {
			t.Fatal("lost value")
		}
		// Updates for an unrelated provider do not block on this one.
		if _, err := store.Modify(ctx, "b", save); err != nil {
			t.Fatal(err)
		}
		return auth.Credential{}, failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	got, err := store.Read(ctx, "a")
	if err != nil || got.Key != "secret" {
		t.Fatal("failed update changed value", err)
	}
	if err := store.Delete(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	list, err := store.List(ctx)
	if err != nil || len(list) != 1 || list[0].ProviderID != "a" || list[0].Type != auth.APIKey {
		t.Fatal(list, err)
	}
	if c, err := store.Read(ctx, "b"); err != nil || c.Type != "" {
		t.Fatal("delete failed", err)
	}
}
