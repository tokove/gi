package wire

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/tokove/gi/ai"
)

func TestSSELineEndings(t *testing.T) {
	for _, sep := range []string{"\n", "\r\n", "\r"} {
		text := strings.Join([]string{
			": ping", "", "event: delta", `data: {"text":`, `data:  "界"}`, "", "data: tail",
		}, sep)
		for _, r := range []io.Reader{strings.NewReader(text), iotest.OneByteReader(strings.NewReader(text))} {
			var got []string
			err := ReadSSE(context.Background(), r, ai.Model{}, ai.StreamOptions{}, func(event []byte) error {
				got = append(got, string(event))
				return nil
			})
			if err != nil || !slices.Equal(got, []string{"{\"text\":\n \"界\"}", "tail"}) {
				t.Errorf("separator %q, reader %T: events %q, error %v", sep, r, got, err)
			}
		}
	}
}

func TestSSEReadFailure(t *testing.T) {
	r := io.MultiReader(strings.NewReader("data: pending\n"), iotest.ErrReader(io.ErrUnexpectedEOF))
	err := ReadSSE(context.Background(), r, ai.Model{}, ai.StreamOptions{}, func([]byte) error {
		t.Error("flushed pending data on transport failure")
		return nil
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("lost transport error", err)
	}
}

func TestSSECancelInFinalHook(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := ai.StreamOptions{OnProviderStreamEvent: func(context.Context, map[string]any, ai.Model) error {
		cancel()
		return nil
	}}
	err := ReadSSE(ctx, strings.NewReader(`data: {"type":"done"}`), ai.Model{}, opts, func([]byte) error {
		t.Error("delivered event after cancellation")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation", err)
	}
}
