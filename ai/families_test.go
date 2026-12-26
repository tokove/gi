package ai_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tokove/gi/ai"
)

func TestTypedCatalog(t *testing.T) {
	ctx := context.Background()
	ms := ai.NewModels()
	p := ai.Provider{ID: "mixed", API: streamBinding(fakeStream("chat")),
		Models: []ai.Model{{ID: "same", API: "chat"}, {ID: "same", API: "draw", Type: ai.ModelTypeImage, Output: []string{"image"}}, {ID: "same", API: "judge", Type: ai.ModelTypeClassifier}},
		Images: map[string]ai.ImagesFunc{"draw": func(_ context.Context, _ ai.Model, _ ai.ImagesContext, x ai.ImagesOptions) (ai.AssistantImages, error) {
			if x.APIKey != "explicit" {
				t.Fatal("request override lost")
			}
			return ai.AssistantImages{Output: []ai.Content{ai.ImageContent{Data: "ok"}}}, nil
		}},
		Classifiers: map[string]ai.ClassifierFunc{"judge": func(_ context.Context, _ ai.Model, _ ai.ClassifierContext, x ai.StreamOptions) (ai.ClassifierResult, error) {
			if x.APIKey != "default" {
				t.Fatal("missing provider credential")
			}
			return ai.ClassifierResult{}, nil
		}},
		Defaults: ai.StreamOptions{APIKey: "default"}}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	delete(p.Images, "draw")
	p.Models[1].Output[0] = "mutated"
	if all, err := ms.AllAvailable(ctx); err != nil || len(all) != 3 {
		t.Fatal(err, len(all))
	}
	if chat, err := ms.ListModels(); err != nil || len(chat) != 1 || chat[0].API != "chat" {
		t.Fatal(err, chat)
	}
	images, err := ms.AvailableOfType(ctx, ai.ModelTypeImage)
	if err != nil || len(images) != 1 || images[0].Output[0] != "image" {
		t.Fatal(err, images)
	}
	if _, err = ms.Complete(ctx, images[0], ai.Context{}, ai.StreamOptions{}); err == nil {
		t.Fatal("image sent as chat")
	}
	out, err := ms.GenerateImages(ctx, images[0], ai.ImagesContext{}, ai.ImagesOptions{StreamOptions: ai.StreamOptions{APIKey: "explicit"}})
	if err != nil || out.StopReason != ai.StopReasonStop || out.Provider != "mixed" || len(out.Output) != 1 {
		t.Fatal(err, out)
	}
	judge, err := ms.ModelOfType(ai.ModelTypeClassifier, "mixed", "same")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ms.Classify(ctx, judge, ai.ClassifierContext{}, ai.StreamOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = ms.SetProvider(p); err == nil {
		t.Fatal("accepted unbound model")
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	res, err := ms.Classify(cancelCtx, judge, ai.ClassifierContext{}, ai.StreamOptions{})
	if !errors.Is(err, context.Canceled) || res.StopReason != ai.StopReasonAborted {
		t.Fatal(err, res)
	}
}

func TestDeferredLifecycle(t *testing.T) {
	ctx := context.Background()
	ms := ai.NewModels()
	m := ai.Model{ID: "chat", API: "one", Provider: "test"}
	h := ai.DeferredHandle{Provider: m.Provider, ModelID: m.ID, API: m.API, ID: "job", PollAfter: time.Second}
	pending := func() ai.EventStream {
		return ai.NewEventStream(func(y func(ai.StreamEvent) bool) {
			if y(ai.StreamEvent{Type: ai.EventStart}) {
				y(ai.StreamEvent{Type: ai.EventDone, Message: ai.AssistantMessage{StopReason: ai.StopReasonDeferred, Deferred: &h}})
			}
		})
	}
	b := streamBinding(func(_ context.Context, _ ai.Model, _ ai.Context, x ai.SimpleStreamOptions) ai.EventStream {
		if x.Deferred == nil || x.Deferred.Window != time.Hour {
			t.Fatal("missing window")
		}
		return pending()
	})
	polls, cancels := 0, 0
	b.FetchDeferred = func(ctx context.Context, m ai.Model, handle ai.DeferredHandle, x ai.DeferredFetchOptions) ai.EventStream {
		polls++
		if handle.ID != h.ID || x.APIKey != "default" || x.Wait != time.Second {
			t.Fatal("fetch options")
		}
		if polls == 1 {
			return pending()
		}
		return fakeStream("ready")(ctx, m, ai.Context{}, ai.SimpleStreamOptions{})
	}
	b.CancelDeferred = func(_ context.Context, _ ai.Model, handle ai.DeferredHandle, x ai.StreamOptions) error {
		cancels++
		if x.APIKey != "override" || handle.ID != "job" {
			t.Fatal("cancel options")
		}
		return nil
	}
	if err := ms.SetProvider(ai.Provider{ID: m.Provider, APIs: map[string]ai.ProviderStreams{m.API: b}, Defaults: ai.StreamOptions{APIKey: "default"}}); err != nil {
		t.Fatal(err)
	}
	got, err := ms.CompleteSimple(ctx, m, ai.Context{}, ai.SimpleStreamOptions{StreamOptions: ai.StreamOptions{Deferred: &ai.DeferredOptions{Window: time.Hour}}})
	if err != nil || got.Deferred == nil || got.StopReason != ai.StopReasonDeferred {
		t.Fatal(err, got)
	}
	opts := ai.DeferredFetchOptions{Wait: time.Second}
	stream := ms.StreamDeferred(ctx, m, *got.Deferred, opts)
	if polls != 0 {
		t.Fatal("eager fetch")
	}
	got, err = stream.Result()
	if err != nil || got.Deferred == nil || polls != 1 {
		t.Fatal(err, got)
	}
	got, err = ms.FetchDeferred(ctx, m, *got.Deferred, opts)
	if err != nil || got.Text() != "ready" || polls != 2 {
		t.Fatal(err, got)
	}
	if err = ms.CancelDeferred(ctx, m, h, ai.StreamOptions{APIKey: "override"}); err != nil || cancels != 1 {
		t.Fatal(err, cancels)
	}
	h.Provider = "other"
	if _, err = ms.FetchDeferred(ctx, m, h, opts); err == nil || polls != 2 {
		t.Fatal("foreign handle accepted")
	}
	if err = ms.CancelDeferred(ctx, m, h, ai.StreamOptions{}); err == nil || cancels != 1 {
		t.Fatal("foreign handle cancelled")
	}
}
