package wire

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokove/gi/ai"
)

func TestRetry(t *testing.T) {
	for _, tc := range []struct {
		status, retries, want int
		after                 string
	}{{429, 1, 2, "0"}, {500, 0, 1, "0"}, {401, 1, 1, "0"}, {503, 2, 1, "999"}} {
		var calls atomic.Int32
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if string(b) != "body" {
				t.Error("missing body")
			}
			if calls.Add(1) == 1 {
				w.Header().Set("Retry-After", tc.after)
				w.WriteHeader(tc.status)
			}
		}))
		body, err := Post(context.Background(), ai.Model{}, h.URL, []byte("body"), nil, ai.StreamOptions{MaxRetries: tc.retries})
		if body != nil {
			body.Close()
		}
		h.Close()
		if int(calls.Load()) != tc.want || (err == nil) != (tc.want == 2) {
			t.Fatal(tc, calls.Load(), err)
		}
	}
}

func TestCancelRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer h.Close()
	_, err := Post(ctx, ai.Model{}, h.URL, nil, nil, ai.StreamOptions{MaxRetries: 1})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
