package ai_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/tokove/gi/ai"
)

func fake(name string) ai.StreamFunc {
	return func(_ context.Context, model ai.Model, _ ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		return func(yield func(ai.AssistantMessageEvent) bool) {
			if !yield(ai.AssistantMessageEvent{Type: ai.EventStart}) {
				return
			}
			yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
				Model: model.ID, Provider: model.Provider, StopReason: ai.Stop,
				Content: []ai.Content{ai.TextContent{Text: name}},
			}})
		}
	}
}

func TestModels(t *testing.T) {
	ms := ai.NewModels()
	var stream ai.StreamFunc = ms.StreamSimple
	p := ai.Provider{ID: "test", APIs: map[string]ai.StreamFunc{"a": fake("one"), "b": fake("two")},
		Models: []ai.Model{{ID: "m", API: "b", Input: []string{"text"}}}}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	delete(p.APIs, "b")
	p.Models[0].Input[0] = "changed"
	catalog, err := ms.GetModels("test")
	if err != nil || catalog[0].Input[0] != "text" {
		t.Fatal(catalog, err)
	}
	catalog[0].Input[0] = "modified"
	model, err := ms.GetModel("test", "m")
	if err != nil || model.Provider != "test" || model.Input[0] != "text" {
		t.Fatal(model, err)
	}
	reply, err := stream(context.Background(), model, ai.Context{}, ai.SimpleStreamOptions{}).Result()
	if err != nil || reply.Text() != "two" {
		t.Fatal(reply, err)
	}
	if _, err := ms.GetModel("test", "unknown"); err == nil {
		t.Fatal("unknown model")
	}
	model.API = "missing"
	if _, err := ms.Complete(context.Background(), model, ai.Context{}, ai.StreamOptions{}); err == nil {
		t.Fatal("missing binding")
	}
	if _, err := ai.NewModels().Complete(context.Background(), model, ai.Context{}, ai.StreamOptions{}); err == nil {
		t.Fatal("registry leak")
	}
	if err := ms.SetProvider(p); err == nil {
		t.Fatal("invalid catalog accepted")
	}
	if _, err := ms.GetModel("test", "m"); err != nil {
		t.Fatal("lost valid registration", err)
	}
}

func TestOptionsAndCancellation(t *testing.T) {
	var ms ai.Models
	authCalls := 0
	def, zero := 0.7, 0.0
	authErr := errors.New("unavailable")
	p := ai.Provider{ID: "p", Defaults: ai.StreamOptions{MaxTokens: 42, Temperature: &def},
		APIKey: func(context.Context) (string, error) { authCalls++; return "", authErr },
		API: func(ctx context.Context, m ai.Model, c ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			if o.APIKey != "override" || o.MaxTokens != 42 || *o.Temperature != 0 || o.Thinking == nil || !*o.Thinking {
				t.Fatal("wrong options")
			}
			return fake("ok")(ctx, m, c, o)
		}}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	m := ai.Model{Provider: p.ID, API: "a", ID: "m"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	yes := true
	opts := ai.SimpleStreamOptions{StreamOptions: ai.StreamOptions{APIKey: "override", Temperature: &zero}, Thinking: &yes}
	if _, err := ms.CompleteSimple(ctx, m, ai.Context{}, opts); err != nil || authCalls != 0 {
		t.Fatal(err, authCalls)
	}
	if _, err := ms.Complete(ctx, m, ai.Context{}, ai.StreamOptions{}); !errors.Is(err, authErr) {
		t.Fatal(err)
	}
	cancel()
	msg, err := ms.Complete(ctx, m, ai.Context{}, ai.StreamOptions{})
	if !errors.Is(err, context.Canceled) || msg.StopReason != ai.Aborted || authCalls != 1 {
		t.Fatal(msg, err, authCalls)
	}
}

func TestConcurrentReplacement(t *testing.T) {
	ms := ai.NewModels()
	p := ai.Provider{ID: "test", API: fake("ok"), Models: []ai.Model{{ID: "m", API: "a"}}}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if i%2 == 0 {
					if err := ms.SetProvider(p); err != nil {
						t.Error(err)
					}
					continue
				}
				m, err := ms.GetModel("test", "m")
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := ms.Complete(context.Background(), m, ai.Context{}, ai.StreamOptions{}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
}
