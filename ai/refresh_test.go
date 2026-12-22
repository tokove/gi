package ai_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/tokove/gi/ai"
)

func TestRefreshCatalog(t *testing.T) {
	ms := ai.NewModels()
	ctx := context.Background()
	baseline := ai.Model{ID: "base", API: "a", Name: "static"}
	dynamic := []ai.Model{
		{ID: "base", API: "a", Name: "updated"},
		{ID: "extra", API: "a", Input: []string{"text"}},
	}
	p := ai.Provider{
		ID: "p", API: streamBinding(fakeStream("ok")), Models: []ai.Model{baseline},
		APIKey: func(context.Context) (string, error) { return "key", nil },
		FetchModels: func(ctx context.Context, o ai.RefreshModelsContext) ([]ai.Model, error) {
			if o.Auth.APIKey != "key" || !o.Force {
				t.Error("missing refresh options")
			}
			if _, err := ms.GetModels("p"); err != nil {
				t.Error(err)
			}
			return dynamic, nil
		},
	}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("fetch failed")
	bad := ai.Provider{
		ID: "bad", API: streamBinding(fakeStream("bad")),
		FetchModels: func(context.Context, ai.RefreshModelsContext) ([]ai.Model, error) { return nil, failure },
	}
	if err := ms.SetProvider(bad); err != nil {
		t.Fatal(err)
	}
	opts := ai.ModelsRefreshOptions{Force: true}
	r := ms.Refresh(ctx, opts)
	if r.Aborted || len(r.Errors) != 1 || !errors.Is(r.Errors["bad"], failure) {
		t.Fatal(r)
	}
	dynamic[1].Input[0] = "mutated"
	got, err := ms.GetModels("p")
	if err != nil || len(got) != 2 || got[0].Name != "updated" || got[1].Input[0] != "text" || got[1].Provider != "p" {
		t.Fatal(got, err)
	}

	opts.Providers = []string{"p", "unknown"}
	dynamic = []ai.Model{{ID: "bad", API: "a", Provider: "other"}}
	r = ms.Refresh(ctx, opts)
	if len(r.Errors) != 1 || r.Errors["p"] == nil {
		t.Fatal(r)
	}
	if _, err := ms.GetModel("p", "extra"); err != nil {
		t.Fatal("failed refresh replaced good catalog", err)
	}
	dynamic = nil
	r = ms.Refresh(ctx, opts)
	got, err = ms.GetModels("p")
	if err != nil || len(r.Errors) != 0 || len(got) != 1 || got[0].Name != "static" {
		t.Fatal(got, r, err)
	}
}

func TestRefreshSuperseded(t *testing.T) {
	for _, action := range []string{"refresh", "delete", "replace", "clear", "cancel"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ms := ai.NewModels()
			started := make(chan struct{})
			var count atomic.Int32
			p := ai.Provider{
				ID: "p", API: streamBinding(fakeStream("ok")),
				FetchModels: func(ctx context.Context, o ai.RefreshModelsContext) ([]ai.Model, error) {
					name := "current"
					if count.Add(1) == 1 {
						close(started)
						<-ctx.Done()
						name = "stale"
					}
					return []ai.Model{{ID: name, API: "a"}}, nil
				},
			}
			if err := ms.SetProvider(p); err != nil {
				t.Fatal(err)
			}
			result := make(chan ai.ModelsRefreshResult, 1)
			go func() { result <- ms.Refresh(ctx, ai.ModelsRefreshOptions{}) }()
			<-started
			switch action {
			case "refresh":
				ms.Refresh(ctx, ai.ModelsRefreshOptions{})
			case "delete":
				ms.DeleteProvider("p")
			case "clear":
				ms.ClearProviders()
			case "replace":
				p.Models = []ai.Model{{ID: "current", API: "a"}}
				if err := ms.SetProvider(p); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
			}
			r := <-result
			if r.Aborted != (action == "cancel") || len(r.Errors) != 0 {
				t.Fatal(r)
			}
			if _, err := ms.GetModel("p", "stale"); err == nil {
				t.Fatal("published stale refresh")
			}
			if action == "refresh" || action == "replace" {
				if _, err := ms.GetModel("p", "current"); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
