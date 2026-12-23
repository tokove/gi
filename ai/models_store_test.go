package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tokove/gi/ai"
)

func TestCatalogCache(t *testing.T) {
	ctx := context.Background()
	var store ai.MemoryCatalogStore
	entry := ai.CatalogEntry{
		Models: []ai.Model{{ID: "m", API: "a", Input: []string{"text"}}},
		ETag:   "tag",
	}
	if err := store.Write(ctx, "p", entry); err != nil {
		t.Fatal(err)
	}
	entry.Models[0].Input[0] = "modified"
	got, err := store.Read(ctx, "p")
	if err != nil || got == nil || got.Models[0].Input[0] != "text" {
		t.Fatal(got, err)
	}
	got.Models[0].Input[0] = "changed"
	again, err := store.Read(ctx, "p")
	if err != nil || again.Models[0].Input[0] != "text" || again.ETag != "tag" {
		t.Fatal(again, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.Delete(canceled, "p"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Read(ctx, "p"); err != nil || got != nil {
		t.Fatal(got, err)
	}
}

func TestOfflineRefresh(t *testing.T) {
	ctx := context.Background()
	var store ai.MemoryCatalogStore
	var keys, requests int
	unavailable := errors.New("offline")
	p := ai.Provider{
		ID: "p", API: streamBinding(fakeStream("ok")),
		Models: []ai.Model{{ID: "baseline", API: "a"}},
		APIKey: func(context.Context) (string, error) { keys++; return "key", nil },
		FetchModels: func(_ context.Context, opts ai.FetchModelsOptions) ([]ai.Model, error) {
			requests++
			if requests > 1 {
				if opts.Stored == nil || opts.Stored.CheckedAt == 0 || len(opts.Stored.Models) != 1 {
					t.Error("missing previous snapshot")
				}
				return nil, unavailable
			}
			return []ai.Model{{
				ID: "live", API: "a",
				Headers: http.Header{"Authorization": {"secret"}},
			}}, nil
		},
	}
	open := func() *ai.Models {
		ms := ai.NewModels()
		ms.CatalogStore = &store
		if err := ms.SetProvider(p); err != nil {
			t.Fatal(err)
		}
		return ms
	}
	if r := open().Refresh(ctx, ai.RefreshOptions{}); len(r.Errors) != 0 {
		t.Fatal(r)
	}
	stored, err := store.Read(ctx, "p")
	if err != nil || stored == nil || len(stored.Models) != 1 || stored.Models[0].Headers != nil {
		t.Fatal("invalid persisted snapshot", err)
	}
	ms := open()
	if r := ms.Refresh(ctx, ai.RefreshOptions{Offline: true}); len(r.Errors) != 0 || keys != 1 || requests != 1 {
		t.Fatal(r, keys, requests)
	}
	if models, err := ms.ListModels(); err != nil || len(models) != 2 {
		t.Fatal(models, err)
	}
	next := open()
	r := next.Refresh(ctx, ai.RefreshOptions{})
	if !errors.Is(r.Errors["p"], unavailable) {
		t.Fatal(r)
	}
	if _, err := next.Model("p", "live"); err != nil {
		t.Fatal(err)
	}
}

type blockedStore struct {
	ai.MemoryCatalogStore
	writes         atomic.Int32
	enter, release chan struct{}
}

func (s *blockedStore) Write(ctx context.Context, id string, e ai.CatalogEntry) error {
	if s.writes.Add(1) == 1 {
		close(s.enter)
		<-s.release
		// Simulate a write already past the point where it can be canceled.
		ctx = context.WithoutCancel(ctx)
	}
	return s.MemoryCatalogStore.Write(ctx, id, e)
}

func TestCatalogWriteOrdering(t *testing.T) {
	ctx := context.Background()
	ms := ai.NewModels()
	store := &blockedStore{enter: make(chan struct{}), release: make(chan struct{})}
	ms.CatalogStore = store
	second := make(chan struct{})
	var calls atomic.Int32
	p := ai.Provider{
		ID: "p", API: streamBinding(fakeStream("ok")),
		FetchModels: func(context.Context, ai.FetchModelsOptions) ([]ai.Model, error) {
			name := "first"
			if calls.Add(1) == 2 {
				name = "second"
				close(second)
			}
			return []ai.Model{{ID: name, API: "a"}}, nil
		},
	}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	done := make(chan ai.RefreshResult, 2)
	run := func() { done <- ms.Refresh(ctx, ai.RefreshOptions{}) }
	go run()
	<-store.enter
	ms.DeleteProvider("p")
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	go run()
	<-second
	close(store.release)
	for range 2 {
		if r := <-done; len(r.Errors) != 0 {
			t.Fatal(r)
		}
	}
	got, err := store.Read(ctx, "p")
	if err != nil || got.Models[0].ID != "second" {
		t.Fatal(got, err)
	}
	if _, err := ms.Model("p", "first"); err == nil {
		t.Fatal("published canceled refresh")
	}
}

func TestModelJSONCompatibility(t *testing.T) {
	const legacy = `{
		"Models": [{
			"ID": "m",
			"API": "openai-responses",
			"Provider": "openai",
			"SupportsMidConvoSystemMessages": true,
			"SupportsMidConvoEffort": true
		}],
		"CheckedAt": 123,
		"ETag": "v1"
	}`
	var entry ai.CatalogEntry
	if err := json.Unmarshal([]byte(legacy), &entry); err != nil {
		t.Fatal(err)
	}
	if len(entry.Models) != 1 || !entry.Models[0].SupportsMidConversationSystemMessages || !entry.Models[0].SupportsMidConversationEffort {
		t.Fatalf("legacy cache fields not decoded: %+v", entry)
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"SupportsMidConvoSystemMessages":true`, `"SupportsMidConvoEffort":true`} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("missing %s in %s", want, encoded)
		}
	}
}
