package ai

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
)

// Provider binds a catalog to a single protocol or to a set keyed by API.
// Protocol functions own their endpoint. They and APIKey must be safe to call
// concurrently and respect cancellation. A nil APIKey permits anonymous calls.
type Provider struct {
	ID       string
	Models   []Model
	API      StreamFunc
	APIs     map[string]StreamFunc
	APIKey   func(context.Context) (string, error)
	Defaults StreamOptions
}

// Models is an application-owned registry. Its zero value is ready for use.
// Lookups and replacements are concurrent-safe. Do not copy it after use.
type Models struct {
	mu        sync.RWMutex
	providers map[string]Provider
}

func NewModels() *Models { return &Models{} }

func cloneModel(m Model) Model {
	m.Input = slices.Clone(m.Input)
	return m
}

// SetProvider atomically replaces the provider with this ID. The catalog,
// defaults and bindings are copied. HTTP clients and functions stay shared.
func (ms *Models) SetProvider(p Provider) error {
	if p.ID == "" {
		return errors.New("ai: missing provider ID")
	}
	if (p.API == nil) == (len(p.APIs) == 0) {
		return errors.New("ai: supply either API or APIs")
	}
	p.Models = slices.Clone(p.Models)
	seen := make(map[string]bool)
	for i, m := range p.Models {
		if m.ID == "" || seen[m.ID] || m.Provider != "" && m.Provider != p.ID {
			return fmt.Errorf("ai: invalid or duplicate model %q for provider %q", m.ID, p.ID)
		}
		if m.API == "" || p.API == nil && p.APIs[m.API] == nil {
			return fmt.Errorf("ai: missing protocol %q for model %q", m.API, m.ID)
		}
		seen[m.ID] = true
		m.Provider = p.ID
		p.Models[i] = cloneModel(m)
	}
	p.APIs = maps.Clone(p.APIs)
	if p.Defaults.Temperature != nil {
		value := *p.Defaults.Temperature
		p.Defaults.Temperature = &value
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.providers == nil {
		ms.providers = make(map[string]Provider)
	}
	ms.providers[p.ID] = p
	return nil
}

func (ms *Models) provider(id string) (Provider, error) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	p, ok := ms.providers[id]
	if !ok {
		return Provider{}, fmt.Errorf("ai: unknown provider %q", id)
	}
	return p, nil
}

// GetModels returns a caller-owned snapshot in catalog order.
func (ms *Models) GetModels(provider string) ([]Model, error) {
	p, err := ms.provider(provider)
	if err != nil {
		return nil, err
	}
	models := slices.Clone(p.Models)
	for i, m := range models {
		models[i] = cloneModel(m)
	}
	return models, nil
}

// GetModel returns a detached model description.
func (ms *Models) GetModel(provider, id string) (Model, error) {
	p, err := ms.provider(provider)
	if err != nil {
		return Model{}, err
	}
	for _, m := range p.Models {
		if m.ID == id {
			return cloneModel(m), nil
		}
	}
	return Model{}, fmt.Errorf("ai: unknown model %q for provider %q", id, provider)
}

func (p Provider) options(ctx context.Context, opts StreamOptions) (StreamOptions, error) {
	if opts.APIKey == "" {
		opts.APIKey = p.Defaults.APIKey
	}
	if opts.APIKey == "" && p.APIKey != nil {
		key, err := p.APIKey(ctx)
		if err != nil {
			return StreamOptions{}, fmt.Errorf("ai: resolving credentials for %q: %w", p.ID, err)
		}
		if key == "" {
			return StreamOptions{}, fmt.Errorf("ai: missing API key for %q", p.ID)
		}
		opts.APIKey = key
	}
	if opts.Temperature == nil && p.Defaults.Temperature != nil {
		temp := *p.Defaults.Temperature
		opts.Temperature = &temp
	}
	if opts.MaxTokens == 0 {
		opts.MaxTokens = p.Defaults.MaxTokens
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = p.Defaults.HTTPClient
	}
	return opts, nil
}

// ErrorEvent records a failed or canceled call without discarding partial output.
func ErrorEvent(msg AssistantMessage, err error) AssistantMessageEvent {
	msg.StopReason = Error
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		msg.StopReason = Aborted
	}
	return AssistantMessageEvent{Type: EventError, Message: msg, Err: err}
}

// Stream returns a lazy stream. The provider is resolved on first iteration.
func (ms *Models) Stream(ctx context.Context, model Model, input Context, opts StreamOptions) AssistantMessageEventStream {
	return ms.StreamSimple(ctx, model, input, SimpleStreamOptions{StreamOptions: opts})
}

// Complete consumes Stream and returns any partial output on failure.
func (ms *Models) Complete(ctx context.Context, model Model, input Context, opts StreamOptions) (AssistantMessage, error) {
	return ms.Stream(ctx, model, input, opts).Result()
}

// StreamSimple is suitable for use as a StreamFunc. It releases the registry
// lock before resolving credentials or invoking application code.
func (ms *Models) StreamSimple(ctx context.Context, model Model, input Context, opts SimpleStreamOptions) AssistantMessageEventStream {
	return NewEventStream(func(yield func(AssistantMessageEvent) bool) {
		fail := func(err error) {
			yield(ErrorEvent(AssistantMessage{Model: model.ID, Provider: model.Provider, API: model.API}, err))
		}
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		p, err := ms.provider(model.Provider)
		if err != nil {
			fail(err)
			return
		}
		stream := p.API
		if stream == nil {
			stream = p.APIs[model.API]
		}
		if stream == nil {
			fail(fmt.Errorf("ai: provider %q has no protocol %q", model.Provider, model.API))
			return
		}
		resolved := opts
		resolved.StreamOptions, err = p.options(ctx, opts.StreamOptions)
		if err != nil {
			fail(err)
			return
		}
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		stream(ctx, model, input, resolved)(yield)
	})
}

// CompleteSimple consumes StreamSimple with provider-neutral options.
func (ms *Models) CompleteSimple(ctx context.Context, model Model, input Context, opts SimpleStreamOptions) (AssistantMessage, error) {
	return ms.StreamSimple(ctx, model, input, opts).Result()
}
