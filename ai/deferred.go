package ai

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// DeferredOptions requests asynchronous submission. A zero window uses
// the provider default. Supported windows depend on the protocol.
type DeferredOptions struct{ Window time.Duration }

// DeferredHandle identifies one outstanding response. Treat Data as opaque.
// ExpiresAt is a Unix timestamp in milliseconds. Zero means unspecified.
type DeferredHandle struct {
	Provider, ModelID, API, ID string
	ExpiresAt                  int64
	PollAfter                  time.Duration
	Data                       json.RawMessage
}

// DeferredFetchOptions controls a single status check. Wait bounds provider
// long polling. A zero value checks once without waiting.
type DeferredFetchOptions struct {
	StreamOptions
	Wait time.Duration
}

func (h DeferredHandle) matches(m Model) bool {
	return h.ID != "" && h.Provider == m.Provider && h.API == m.API && h.ModelID == m.ID
}

// StreamDeferred performs one fetch. A pending request returns another
// StopReasonDeferred result. The host owns the polling schedule.
func (ms *Models) StreamDeferred(ctx context.Context, m Model, h DeferredHandle, opts DeferredFetchOptions) EventStream {
	return ms.dispatch(ctx, m, opts.StreamOptions, func(b ProviderStreams, x StreamOptions) EventStream {
		if !h.matches(m) || opts.Wait < 0 || b.FetchDeferred == nil {
			return NewEventStream(func(y func(StreamEvent) bool) {
				y(ErrorEvent(AssistantMessage{Model: m.ID, API: m.API, Provider: m.Provider}, errors.New("ai: invalid or unsupported deferred fetch")))
			})
		}
		opts.StreamOptions = x
		return b.FetchDeferred(ctx, m, h, opts)
	})
}

// FetchDeferred consumes StreamDeferred and returns its terminal message.
func (ms *Models) FetchDeferred(ctx context.Context, m Model, h DeferredHandle, opts DeferredFetchOptions) (AssistantMessage, error) {
	return ms.StreamDeferred(ctx, m, h, opts).Result()
}

// CancelDeferred requests provider cancellation once. Cancelling a local
// fetch context alone does not cancel a remote submission.
func (ms *Models) CancelDeferred(ctx context.Context, m Model, h DeferredHandle, opts StreamOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := ms.lookupProvider(m.Provider)
	if err != nil {
		return err
	}
	b := p.API
	if b.Stream == nil {
		b = p.APIs[m.API]
	}
	if m.modelType() != ModelTypeChat || !h.matches(m) || b.CancelDeferred == nil {
		return errors.New("ai: invalid or unsupported deferred cancellation")
	}
	x, err := ms.options(ctx, p, m, opts)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.CancelDeferred(ctx, m, h, x)
}
