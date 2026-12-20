package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestToolRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var output strings.Builder
	if err := run(ctx, &output); err != nil {
		t.Fatal(err)
	}
	const want = "Calling stock\n12 units available.\nRecorded 5 messages (including tool declarations).\n"
	if got := output.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
