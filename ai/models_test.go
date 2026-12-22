package ai_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/tokove/gi/ai"
)

func streamBinding(fn ai.StreamFunc) ai.ProviderStreams {
	return ai.ProviderStreams{StreamSimple: fn, Stream: func(ctx context.Context, m ai.Model, c ai.Context, o ai.StreamOptions) ai.AssistantMessageEventStream {
		return fn(ctx, m, c, ai.SimpleStreamOptions{StreamOptions: o})
	}}
}

func fakeStream(name string) ai.StreamFunc {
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
	p := ai.Provider{ID: "test", APIs: map[string]ai.ProviderStreams{"a": streamBinding(fakeStream("one")), "b": streamBinding(fakeStream("two"))},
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
		API: streamBinding(func(ctx context.Context, m ai.Model, c ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			if o.APIKey != "override" || o.MaxTokens != 42 || *o.Temperature != 0 || o.Thinking == nil || !*o.Thinking {
				t.Fatal("wrong options")
			}
			return fakeStream("ok")(ctx, m, c, o)
		})}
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
	p := ai.Provider{ID: "test", API: streamBinding(fakeStream("ok")), Models: []ai.Model{{ID: "m", API: "a"}}}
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

func TestSeparateProtocolEntryPoints(t *testing.T) {
	ms := ai.NewModels()
	b := streamBinding(fakeStream("simple"))
	b.Stream = func(ctx context.Context, m ai.Model, c ai.Context, o ai.StreamOptions) ai.AssistantMessageEventStream {
		if o.ProtocolOptions != "native" || o.Headers.Get("X-Test") != "request" || o.Headers.Get("X-Other") != "model" {
			t.Fatal("raw options or header precedence")
		}
		return fakeStream("raw")(ctx, m, c, ai.SimpleStreamOptions{})
	}
	model := ai.Model{ID: "m", API: "test", Headers: map[string][]string{"X-Test": {"model"}, "X-Other": {"model"}}, ThinkingLevelMap: map[ai.ThinkingLevel]string{ai.ThinkingHigh: "high"}}
	p := ai.Provider{ID: "test", Models: []ai.Model{model}, API: b, Defaults: ai.StreamOptions{Headers: map[string][]string{"X-Other": {"default"}}}}
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	model.Headers.Set("X-Other", "modified")
	model.ThinkingLevelMap[ai.ThinkingHigh] = "modified"
	m, err := ms.GetModel("test", "m")
	if err != nil || m.ThinkingLevelMap[ai.ThinkingHigh] != "high" {
		t.Fatal(m, err)
	}
	ctx := context.Background()
	raw, err := ms.Complete(ctx, m, ai.Context{}, ai.StreamOptions{ProtocolOptions: "native", Headers: map[string][]string{"x-test": {"request"}}})
	if err != nil || raw.Text() != "raw" {
		t.Fatal(raw, err)
	}
	simple, err := ms.CompleteSimple(ctx, m, ai.Context{}, ai.SimpleStreamOptions{})
	if err != nil || simple.Text() != "simple" {
		t.Fatal(simple, err)
	}
}

func TestProviderLifecycle(t *testing.T) {
	ms := ai.NewModels()
	add := func(id, name string) {
		t.Helper()
		p := ai.Provider{ID: id, APIs: map[string]ai.ProviderStreams{"a": streamBinding(fakeStream(name))}, Models: []ai.Model{{ID: name, API: "a", Input: []string{"text"}}}}
		if err := ms.SetProvider(p); err != nil {
			t.Fatal(err)
		}
	}
	add("b", "one")
	add("a", "two")
	add("b", "three")
	ps := ms.GetProviders()
	if len(ps) != 2 || ps[0].ID != "b" || ps[1].ID != "a" {
		t.Fatal("registration order")
	}
	delete(ps[0].APIs, "a")
	ps[0].Models[0].Input[0] = "modified"
	p, err := ms.GetProvider("b")
	if err != nil || p.Models[0].Input[0] != "text" || p.APIs["a"].Stream == nil {
		t.Fatal("registry mutated", err)
	}
	p.Models[0].ID = "changed"
	all, err := ms.GetModels()
	if err != nil || len(all) != 2 || all[0].ID != "three" || all[1].ID != "two" {
		t.Fatal(all, err)
	}
	ms.DeleteProvider("missing")
	ms.DeleteProvider("b")
	if _, err := ms.GetProvider("b"); err == nil {
		t.Fatal("deleted provider still available")
	}
	add("b", "again")
	if ms.GetProviders()[0].ID != "a" {
		t.Fatal("re-registration order")
	}
	ms.ClearProviders()
	if models, err := ms.GetModels(); err != nil || len(models) != 0 || len(ms.GetProviders()) != 0 {
		t.Fatal(models, err)
	}
	add("b", "ready")
}

func TestConcurrentProviderLifecycle(t *testing.T) {
	var ms ai.Models
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 30 {
				switch i {
				case 0:
					if err := ms.SetProvider(ai.Provider{ID: "p", API: streamBinding(fakeStream("ok"))}); err != nil {
						t.Error(err)
					}
				case 1:
					ms.DeleteProvider("p")
				case 2:
					ms.ClearProviders()
				case 3:
					ms.GetProviders()
					ms.GetModels()
					ms.GetProvider("p")
				}
			}
		}()
	}
	wg.Wait()
}

func TestClampThinkingLevel(t *testing.T) {
	model := ai.Model{
		Reasoning: true,
		ThinkingLevelMap: map[ai.ThinkingLevel]string{
			ai.ThinkingOff:     "",
			ai.ThinkingMinimal: "",
			ai.ThinkingMedium:  "",
			ai.ThinkingMax:     "max",
		},
	}
	for requested, want := range map[ai.ThinkingLevel]ai.ThinkingLevel{
		ai.ThinkingOff:    ai.ThinkingLow,
		ai.ThinkingMedium: ai.ThinkingHigh,
		ai.ThinkingXHigh:  ai.ThinkingMax,
		ai.ThinkingHigh:   ai.ThinkingHigh,
	} {
		if got := ai.ClampThinkingLevel(model, requested); got != want {
			t.Errorf("%s got %s, want %s", requested, got, want)
		}
	}
	model.ThinkingLevelMap = nil
	if got := ai.ClampThinkingLevel(model, ai.ThinkingMax); got != ai.ThinkingHigh {
		t.Fatal(got)
	}
	model.Reasoning = false
	if got := ai.ClampThinkingLevel(model, ai.ThinkingHigh); got != ai.ThinkingOff {
		t.Fatal(got)
	}
}
