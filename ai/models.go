package ai

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/tokove/gi/ai/auth"
)

// Provider binds a catalog to a single protocol or to a set keyed by API.
// Protocol functions own their endpoint. They and APIKey must be safe to call
// concurrently and respect cancellation. Omit APIKey, AmbientAuth and OAuth
// to permit anonymous calls.
type Provider struct {
	// Images and Classifiers bind non-chat operations by API ID.
	Images      map[string]ImagesFunc
	Classifiers map[string]ClassifierFunc
	ID          string
	Models      []Model
	API         ProviderStreams
	APIs        map[string]ProviderStreams
	APIKey      func(context.Context) (string, error)
	// AmbientAuth returns the non-secret name of a configured SDK credential
	// source, or "" if absent. Called without a key, it must not fetch tokens.
	// The protocol obtains the actual credentials when sending the request.
	AmbientAuth func() string
	OAuth       auth.OAuthProvider
	Defaults    StreamOptions
	// FetchModels optionally discovers additional models. It must honor ctx
	// and may run concurrently with other calls, including another refresh.
	FetchModels func(context.Context, FetchModelsOptions) ([]Model, error)
	// CatalogSource identifies an authoritative catalog, such as a gateway
	// origin. Its snapshots replace the baseline, including empty results.
	// Cached snapshots must match this source. Leave empty for overlays.
	CatalogSource string
}

// Models is an application-owned registry. Its zero value is ready for use.
// Lookups and replacements are concurrent-safe. Do not copy it after use.
type Models struct {
	// Credentials is optionally supplied by the host before first use.
	// NewModels installs an independent in-memory store. Do not replace it
	// while the registry is in use.
	Credentials auth.CredentialStore
	// CatalogStore holds dynamic catalogs by provider. Configure it before
	// first use. A nil store disables caching.
	CatalogStore CatalogStore

	mu        sync.RWMutex
	providers map[string]Provider
	order     []string
	refreshes map[string]*catalogRefresh
	writes    map[string]chan struct{}
}

// NewModels returns a registry with independent in-memory credential and catalog stores.
func NewModels() *Models {
	return &Models{
		Credentials:  &auth.MemoryCredentialStore{},
		CatalogStore: &MemoryCatalogStore{},
	}
}

func cloneModel(m Model) Model {
	m.Output = slices.Clone(m.Output)
	m.Input = slices.Clone(m.Input)
	m.CostTiers = slices.Clone(m.CostTiers)
	m.ThinkingLevelMap = maps.Clone(m.ThinkingLevelMap)
	m.SamplingParams = maps.Clone(m.SamplingParams)
	m.SamplingParamsByThinkingLevel = maps.Clone(m.SamplingParamsByThinkingLevel)
	for level, params := range m.SamplingParamsByThinkingLevel {
		m.SamplingParamsByThinkingLevel[level] = maps.Clone(params)
	}
	m.Headers = m.Headers.Clone()
	return m
}

// SetProvider atomically replaces the provider with this ID. The catalog,
// defaults and bindings are copied. HTTP clients and functions stay shared.
func (ms *Models) SetProvider(p Provider) error {
	if p.ID == "" {
		return errors.New("ai: missing provider ID")
	}
	single := p.API.Stream != nil || p.API.StreamSimple != nil
	if single && len(p.APIs) > 0 || !single && len(p.APIs)+len(p.Images)+len(p.Classifiers) == 0 {
		return errors.New("ai: supply either API or APIs")
	}
	if single && (p.API.Stream == nil || p.API.StreamSimple == nil) {
		return errors.New("ai: incomplete protocol binding")
	}
	for id, binding := range p.APIs {
		if id == "" || binding.Stream == nil || binding.StreamSimple == nil {
			return fmt.Errorf("ai: incomplete protocol binding %q", id)
		}
	}
	for id, fn := range p.Images {
		if id == "" || fn == nil {
			return errors.New("ai: invalid image binding")
		}
	}
	for id, fn := range p.Classifiers {
		if id == "" || fn == nil {
			return errors.New("ai: invalid classifier binding")
		}
	}
	if err := validateCatalog(p); err != nil {
		return err
	}
	p = cloneProvider(p)
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.providers == nil {
		ms.providers = make(map[string]Provider)
	}
	if _, exists := ms.providers[p.ID]; !exists {
		ms.order = append(ms.order, p.ID)
	}
	ms.removeRefresh(p.ID)
	if p.FetchModels != nil {
		if ms.refreshes == nil {
			ms.refreshes = make(map[string]*catalogRefresh)
		}
		state := &catalogRefresh{}
		if p.CatalogSource == "" {
			state.baseline = p.Models
		}
		ms.refreshes[p.ID] = state
	}
	ms.providers[p.ID] = p
	return nil
}

func validateCatalog(p Provider) error {
	seen := make(map[modelKey]bool)
	for _, m := range p.Models {
		if m.ID == "" || seen[m.key()] || m.Provider != "" && m.Provider != p.ID {
			return fmt.Errorf("ai: invalid or duplicate model %q for provider %q", m.ID, p.ID)
		}
		bound := false
		switch m.modelType() {
		case ModelTypeChat:
			bound = p.API.Stream != nil || p.APIs[m.API].Stream != nil
		case ModelTypeImage:
			bound = p.Images[m.API] != nil
		case ModelTypeClassifier:
			bound = p.Classifiers[m.API] != nil
		}
		if m.API == "" || !bound {
			return fmt.Errorf("ai: missing protocol %q for model %q", m.API, m.ID)
		}
		seen[m.key()] = true
	}
	return nil
}

func cloneProvider(p Provider) Provider {
	p.Defaults.Headers = p.Defaults.Headers.Clone()
	p.Defaults.SamplingParams = maps.Clone(p.Defaults.SamplingParams)
	p.Models = slices.Clone(p.Models)
	for i, m := range p.Models {
		m.Provider = p.ID
		p.Models[i] = cloneModel(m)
	}
	p.Images = maps.Clone(p.Images)
	p.Classifiers = maps.Clone(p.Classifiers)
	if p.Defaults.Deferred != nil {
		d := *p.Defaults.Deferred
		p.Defaults.Deferred = &d
	}
	p.APIs = maps.Clone(p.APIs)
	if p.Defaults.Temperature != nil {
		value := *p.Defaults.Temperature
		p.Defaults.Temperature = &value
	}
	return p
}

// Provider returns a copy of the provider, or an error for an unknown ID.
// Clients, functions and opaque protocol options remain shared and must be
// treated as read-only. Provider defaults may include credentials.
func (ms *Models) Provider(providerID string) (Provider, error) {
	p, err := ms.lookupProvider(providerID)
	if err != nil {
		return Provider{}, err
	}
	return cloneProvider(p), nil
}

// Providers returns provider snapshots in registration order. Replacing a
// provider retains its position. Treat credentials as confidential.
func (ms *Models) Providers() []Provider {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	out := make([]Provider, 0, len(ms.order))
	for _, id := range ms.order {
		out = append(out, cloneProvider(ms.providers[id]))
	}
	return out
}

// DeleteProvider removes a registration. Requests that have already resolved
// it keep their existing binding. Unknown IDs are ignored.
func (ms *Models) DeleteProvider(providerID string) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if _, ok := ms.providers[providerID]; ok {
		ms.removeRefresh(providerID)
		delete(ms.providers, providerID)
		i := slices.Index(ms.order, providerID)
		ms.order = slices.Delete(ms.order, i, i+1)
	}
}

// ClearProviders removes all registrations without interrupting active calls.
func (ms *Models) ClearProviders() {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	for id := range ms.refreshes {
		ms.removeRefresh(id)
	}
	ms.providers = nil
	ms.order = nil
}

func (ms *Models) lookupProvider(providerID string) (Provider, error) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	p, ok := ms.providers[providerID]
	if !ok {
		return Provider{}, fmt.Errorf("ai: unknown provider %q", providerID)
	}
	return p, nil
}

// ListModels returns a caller-owned chat snapshot of one catalog, or of all
// catalogs in registration order if the provider ID is omitted.
func (ms *Models) ListModels(providerID ...string) ([]Model, error) {
	return ms.ModelsOfType(ModelTypeChat, providerID...)
}

// AllModels returns every catalog entry, including images and classifiers.
func (ms *Models) AllModels(providerID ...string) ([]Model, error) {
	if len(providerID) > 1 {
		return nil, errors.New("ai: expected at most one provider ID")
	}
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	ids := ms.order
	if len(providerID) == 1 {
		ids = providerID
	}
	var models []Model
	for _, id := range ids {
		p, ok := ms.providers[id]
		if !ok {
			return nil, fmt.Errorf("ai: unknown provider %q", id)
		}
		for _, m := range p.Models {
			models = append(models, cloneModel(m))
		}
	}
	return models, nil
}

// Model returns a detached chat model description.
func (ms *Models) Model(providerID, modelID string) (Model, error) {
	return ms.ModelOfType(ModelTypeChat, providerID, modelID)
}

// ModelOfType looks up a model by operation, provider and ID.
func (ms *Models) ModelOfType(kind ModelType, providerID, modelID string) (Model, error) {
	p, err := ms.lookupProvider(providerID)
	if err != nil {
		return Model{}, err
	}
	for _, m := range p.Models {
		if m.ID == modelID && m.modelType() == kind {
			return cloneModel(m), nil
		}
	}
	return Model{}, fmt.Errorf("ai: unknown model %q for provider %q", modelID, providerID)
}

func (ms *Models) options(ctx context.Context, p Provider, model Model, opts StreamOptions) (StreamOptions, error) {
	resolved, err := ms.resolveProviderAuth(ctx, p, model, opts, nil)
	if err != nil {
		return StreamOptions{}, err
	}
	opts.APIKey = resolved.APIKey
	opts.Headers = resolved.Headers
	if opts.OnPayload == nil {
		opts.OnPayload = p.Defaults.OnPayload
	}
	if opts.OnResponse == nil {
		opts.OnResponse = p.Defaults.OnResponse
	}
	if opts.OnProviderStreamEvent == nil {
		opts.OnProviderStreamEvent = p.Defaults.OnProviderStreamEvent
	}
	if p.Defaults.SamplingParams != nil {
		params := maps.Clone(p.Defaults.SamplingParams)
		maps.Copy(params, opts.SamplingParams)
		opts.SamplingParams = params
	}
	if opts.Temperature == nil && p.Defaults.Temperature != nil {
		temp := *p.Defaults.Temperature
		opts.Temperature = &temp
	}
	if opts.CacheRetention == "" {
		opts.CacheRetention = p.Defaults.CacheRetention
	}
	if opts.SessionID == "" {
		opts.SessionID = p.Defaults.SessionID
	}
	if opts.MaxRetryDelay == 0 {
		opts.MaxRetryDelay = p.Defaults.MaxRetryDelay
	}
	if opts.MaxTokens == 0 {
		opts.MaxTokens = p.Defaults.MaxTokens
	}
	if opts.ProtocolOptions == nil {
		opts.ProtocolOptions = p.Defaults.ProtocolOptions
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = p.Defaults.HTTPClient
	}
	return opts, nil
}

// ErrorEvent records a failed or canceled call without discarding partial output.
func ErrorEvent(msg AssistantMessage, err error) StreamEvent {
	msg.StopReason = StopReasonError
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		msg.StopReason = StopReasonAborted
	} else if err != nil && (errors.Is(err, ErrContextOverflow) || overflowText(msg.Provider, err.Error())) {
		msg.ErrorMessage = ErrContextOverflow.Error()
	}
	return StreamEvent{Type: EventError, Message: msg, Err: err}
}

// Stream returns a lazy stream. The provider is resolved on first iteration.
func (ms *Models) Stream(ctx context.Context, model Model, input Context, opts StreamOptions) EventStream {
	return ms.dispatch(ctx, model, opts, func(binding ProviderStreams, resolved StreamOptions) EventStream {
		return binding.Stream(ctx, model, input, resolved)
	})
}

// Complete consumes Stream and returns any partial output on failure.
func (ms *Models) Complete(ctx context.Context, model Model, input Context, opts StreamOptions) (AssistantMessage, error) {
	return ms.Stream(ctx, model, input, opts).Result()
}

// StreamSimple is suitable for use as a StreamFunc. It releases the registry
// lock before resolving credentials or invoking application code.
func (ms *Models) StreamSimple(ctx context.Context, model Model, input Context, opts SimpleStreamOptions) EventStream {
	return ms.dispatch(ctx, model, opts.StreamOptions, func(binding ProviderStreams, resolved StreamOptions) EventStream {
		simple := opts
		simple.StreamOptions = resolved
		return binding.StreamSimple(ctx, model, input, simple)
	})
}

func (ms *Models) dispatch(ctx context.Context, model Model, opts StreamOptions, invoke func(ProviderStreams, StreamOptions) EventStream) EventStream {
	return NewEventStream(func(yield func(StreamEvent) bool) {
		fail := func(err error) {
			yield(ErrorEvent(AssistantMessage{Model: model.ID, Provider: model.Provider, API: model.API}, err))
		}
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		p, err := ms.lookupProvider(model.Provider)
		if err != nil {
			fail(err)
			return
		}
		if model.modelType() != ModelTypeChat {
			fail(errors.New("ai: expected a chat model"))
			return
		}
		stream := p.API
		if stream.Stream == nil {
			stream = p.APIs[model.API]
		}
		if stream.Stream == nil {
			fail(fmt.Errorf("ai: provider %q has no protocol %q", model.Provider, model.API))
			return
		}
		if opts.Deferred == nil && p.Defaults.Deferred != nil {
			d := *p.Defaults.Deferred
			opts.Deferred = &d
		}
		if opts.Deferred != nil && stream.FetchDeferred == nil {
			fail(errors.New("ai: deferred submission unsupported"))
			return
		}
		resolved, err := ms.options(ctx, p, model, opts)
		if err != nil {
			fail(err)
			return
		}
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		invoke(stream, resolved)(yield)
	})
}

// CompleteSimple consumes StreamSimple with provider-neutral options.
func (ms *Models) CompleteSimple(ctx context.Context, model Model, input Context, opts SimpleStreamOptions) (AssistantMessage, error) {
	return ms.StreamSimple(ctx, model, input, opts).Result()
}

// ResolveSamplingParams merges model, clamped thinking level and request
// settings in increasing precedence. The result shares nested values.
func ResolveSamplingParams(m Model, level ThinkingLevel, request SamplingParams) SamplingParams {
	if len(m.SamplingParams)+len(m.SamplingParamsByThinkingLevel)+len(request) == 0 {
		return nil
	}
	out := make(SamplingParams)
	maps.Copy(out, m.SamplingParams)
	maps.Copy(out, m.SamplingParamsByThinkingLevel[ClampThinkingLevel(m, level)])
	maps.Copy(out, request)
	return out
}

// SupportedThinkingLevels returns levels in increasing effort order.
// A present but empty mapping disables a level. The two highest levels
// require an explicit mapping.
func SupportedThinkingLevels(model Model) []ThinkingLevel {
	if !model.Reasoning {
		return []ThinkingLevel{ThinkingOff}
	}
	var supported []ThinkingLevel
	for _, level := range thinkingLevels() {
		name, ok := model.ThinkingLevelMap[level]
		if ok && name == "" {
			continue
		}
		if !ok && (level == ThinkingXHigh || level == ThinkingMax) {
			continue
		}
		supported = append(supported, level)
	}
	return supported
}

func thinkingLevels() []ThinkingLevel {
	return []ThinkingLevel{
		ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium,
		ThinkingHigh, ThinkingXHigh, ThinkingMax,
	}
}

// ClampThinkingLevel selects the next supported effort, falling back to
// the highest available level if the request exceeds the model's range.
func ClampThinkingLevel(model Model, level ThinkingLevel) ThinkingLevel {
	supported := SupportedThinkingLevels(model)
	if len(supported) == 0 {
		return ThinkingOff
	}
	levels := thinkingLevels()
	start := slices.Index(levels, level)
	for _, candidate := range supported {
		if slices.Index(levels, candidate) >= start {
			return candidate
		}
	}
	return supported[len(supported)-1]
}

// CalculateCost estimates cost from disjoint token counts. Reasoning is part
// of output and must not be billed a second time.
func CalculateCost(model Model, usage Usage) UsageCost {
	rates := model.Cost
	threshold := -1
	for _, tier := range model.CostTiers {
		if usage.Input+usage.CacheRead+usage.CacheWrite > tier.InputTokensAbove && tier.InputTokensAbove > threshold {
			threshold = tier.InputTokensAbove
			rates = tier.ModelCost
		}
	}
	c := UsageCost{
		Input:      float64(usage.Input) * rates.Input / 1e6,
		Output:     float64(usage.Output) * rates.Output / 1e6,
		CacheRead:  float64(usage.CacheRead) * rates.CacheRead / 1e6,
		CacheWrite: float64(usage.CacheWrite) * rates.CacheWrite / 1e6,
	}
	c.Total = c.Input + c.Output + c.CacheRead + c.CacheWrite
	return c
}
