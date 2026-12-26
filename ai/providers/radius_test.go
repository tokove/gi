package providers_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/providers/radius"
)

func TestRadiusCatalog(t *testing.T) {
	ctx := context.Background()
	var store ai.MemoryCatalogStore
	payload := `{
 "baseUrl":"https://radius.pi.dev/v1",
 "models":[{"id":"x","name":"Chat","input":["text"],"cost":{"input":0.1},"reasoning":true,"contextWindow":32000,"maxTokens":1000,"headers":{"Authorization":"untrusted"}}],
 "decision":[{"id":"x","name":"Judge","input":["text"],"cost":{},"contextWindow":1200}],
 "images":[{"id":"x","name":"Image","input":["audio","text"],"output":["image","video"],"cost":{}},
 {"id":"skip","name":"Invalid","input":["text"],"output":["text"],"cost":{}}]
 }`
	calls := 0
	p := radius.New()
	p.Defaults.APIKey = "test"
	p.Defaults.HTTPClient = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != "https://radius.pi.dev/v1/config" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("invalid gateway request")
		}
		return response(payload), nil
	})}
	open := func() *ai.Models {
		ms := ai.NewModels()
		ms.CatalogStore = &store
		if err := ms.SetProvider(p); err != nil {
			t.Fatal(err)
		}
		return ms
	}
	ms := open()
	check := func(ms *ai.Models) {
		t.Helper()
		all, err := ms.AllModels("radius")
		if err != nil || len(all) != 3 {
			t.Fatal("expected three account models", len(all), err)
		}
		chat, err := ms.ListModels("radius")
		if err != nil || len(chat) != 1 || chat[0].ID != "x" || chat[0].Headers != nil || chat[0].Cost.Input != 0.1 || !chat[0].Reasoning {
			t.Fatal("wrong chat model", err)
		}
		judge, err := ms.ModelOfType(ai.ModelTypeClassifier, "radius", "x")
		if err != nil || judge.API != "pi-decision" {
			t.Fatal("wrong classifier", err)
		}
		image, err := ms.ModelOfType(ai.ModelTypeImage, "radius", "x")
		if err != nil || image.API != "pi-image" || !slices.Equal(image.Input, []string{"text"}) || !slices.Equal(image.Output, []string{"image"}) {
			t.Fatal("wrong modalities", err)
		}
	}
	if r := ms.Refresh(ctx, ai.RefreshOptions{}); len(r.Errors) != 0 {
		t.Fatal(r)
	}
	check(ms)
	saved, err := store.Read(ctx, p.ID)
	if err != nil || saved == nil || saved.Source != "https://radius.pi.dev" {
		t.Fatal("missing source", err)
	}
	offline := open()
	if r := offline.Refresh(ctx, ai.RefreshOptions{Offline: true}); len(r.Errors) != 0 || calls != 1 {
		t.Fatal(r, calls)
	}
	check(offline)
	for _, source := range []string{"", "https://other.example"} {
		saved.Source = source
		if err := store.Write(ctx, p.ID, *saved); err != nil {
			t.Fatal(err)
		}
		other := open()
		if r := other.Refresh(ctx, ai.RefreshOptions{Offline: true}); len(r.Errors) != 0 || calls != 1 {
			t.Fatal(r, calls)
		}
		if _, err := other.Model("radius", "x"); err == nil {
			t.Fatal("restored a foreign catalog")
		}
	}
	payload = `{"baseUrl":"https://other.example/v1","models":[]}`
	if r := ms.Refresh(ctx, ai.RefreshOptions{}); r.Errors["radius"] == nil {
		t.Fatal("accepted foreign endpoint")
	}
	check(ms)
	payload = `{"baseUrl":"https://radius.pi.dev/v1","models":[]}`
	if r := ms.Refresh(ctx, ai.RefreshOptions{}); len(r.Errors) != 0 {
		t.Fatal(r)
	}
	if all, err := ms.AllModels(); err != nil || len(all) != 0 {
		t.Fatal("disabled models returned", err)
	}
	empty := open()
	if r := empty.Refresh(ctx, ai.RefreshOptions{Offline: true}); len(r.Errors) != 0 {
		t.Fatal(r)
	}
	if all, err := empty.AllModels(); err != nil || len(all) != 0 {
		t.Fatal("lost empty snapshot", err)
	}
}
