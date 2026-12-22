package deepseek_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/providers/deepseek"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProviderStream(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	ms := ai.NewModels()
	if err := ms.SetProvider(deepseek.New()); err != nil {
		t.Fatal(err)
	}
	m, err := ms.GetModel("deepseek", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	calls := 0
	opts := ai.StreamOptions{HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		defer r.Body.Close()
		if r.URL.String() != "https://api.deepseek.com/chat/completions" || r.Header.Get("Authorization") != "Bearer fake" {
			t.Error("unexpected endpoint or auth")
		}
		data := "data: " + `{"choices":[{"delta":{"content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"prompt_cache_hit_tokens":1,"completion_tokens":1,"total_tokens":5}}` + "\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})}}
	if _, err := ms.Complete(ctx, m, ai.Context{}, opts); err == nil || calls != 0 {
		t.Fatal("missing key should fail before HTTP")
	}
	t.Setenv("DEEPSEEK_API_KEY", "fake")
	stream := ms.Stream(ctx, m, ai.Context{Messages: []ai.Message{ai.User("test")}}, opts)
	for event := range stream {
		if event.Type == ai.EventDone {
			got, err := stream.Result()
			if err != nil || got.Text() != "OK" || calls != 1 {
				t.Fatalf("terminal result: %v, %v, requests=%d", got, err, calls)
			}
		}
	}
	reply, err := stream.Result()
	if err != nil || reply.Text() != "OK" || reply.Usage.Cost.Total <= 0 || reply.Usage.Input != 3 || reply.Usage.CacheRead != 1 || calls != 1 {
		t.Fatal(reply, err)
	}
}

func TestLive(t *testing.T) {
	if os.Getenv("GI_LIVE_DEEPSEEK") != "1" {
		t.Skip("set GI_LIVE_DEEPSEEK=1 and DEEPSEEK_API_KEY to make a paid request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ms := ai.NewModels()
	if err := ms.SetProvider(deepseek.New()); err != nil {
		t.Fatal(err)
	}
	m, err := ms.GetModel("deepseek", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	thinking := false
	reply, err := ms.CompleteSimple(ctx, m, ai.Context{Messages: []ai.Message{ai.User("Reply with OK.")}}, ai.SimpleStreamOptions{
		StreamOptions: ai.StreamOptions{MaxTokens: 32}, Thinking: &thinking,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text() == "" {
		t.Fatal("empty reply")
	}
}
