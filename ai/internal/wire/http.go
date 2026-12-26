// Package wire shares HTTP and event handling across model protocols.
package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tokove/gi/ai"
)

func Post(ctx context.Context, model ai.Model, endpoint string, body []byte, headers http.Header, opts ai.StreamOptions) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.OnPayload != nil {
		// Decode a private copy so mutations cannot reach the transcript,
		// tool schemas or model defaults. Preserve large argument integers.
		var payload map[string]any
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		if err := dec.Decode(&payload); err != nil {
			return nil, err
		}
		replacement, err := opts.OnPayload(ctx, payload, model)
		if err != nil {
			return nil, err
		}
		if replacement != nil {
			payload = replacement
		}
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	client := opts.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	// A redirect must not forward custom key headers to another origin.
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		for _, src := range []http.Header{headers, opts.Headers} {
			for k, v := range src {
				req.Header[http.CanonicalHeaderKey(k)] = slices.Clone(v)
			}
		}
		res, err := c.Do(req)
		if err != nil {
			return nil, err
		}
		if opts.OnResponse != nil {
			meta := ai.ProviderResponse{StatusCode: res.StatusCode, Headers: res.Header.Clone()}
			if err := opts.OnResponse(ctx, meta, model); err != nil {
				res.Body.Close()
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				res.Body.Close()
				return nil, err
			}
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			return res.Body, nil
		}
		if res.StatusCode == http.StatusTooManyRequests {
			// A quota failure often shares the same status as transient throttling.
			// Classify it here so neither retry layer needs the provider body.
			data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
			msg := ai.AssistantMessage{StopReason: ai.StopReasonError, ErrorMessage: "rate limit: " + string(data)}
			if !ai.IsRetryableAssistantError(msg, nil) {
				res.Body.Close()
				return nil, fmt.Errorf("%w: quota exceeded", &ai.HTTPError{StatusCode: res.StatusCode})
			}
		}
		// Decisions gateway timeouts are deterministic for oversized inputs.
		if delay, ok := retryDelay(res, attempt, opts); ok && !(model.API == "openai-decisions" && res.StatusCode == http.StatusGatewayTimeout) {
			res.Body.Close()
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			continue
		}
		defer res.Body.Close()
		statusErr := &ai.HTTPError{StatusCode: res.StatusCode}
		if res.StatusCode == 413 {
			return nil, fmt.Errorf("%w: %w", statusErr, ai.ErrContextOverflow)
		}
		if res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != 429 {
			data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
			if OverflowResponse(model.Provider, data) {
				return nil, fmt.Errorf("%w: %w", statusErr, ai.ErrContextOverflow)
			}
		}
		return nil, statusErr
	}
}

func Bearer(key string) http.Header {
	h := make(http.Header)
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	return h
}

func retryDelay(res *http.Response, attempt int, opts ai.StreamOptions) (time.Duration, bool) {
	if attempt >= opts.MaxRetries {
		return 0, false
	}
	switch res.StatusCode {
	case 408, 429, 500, 502, 503, 504, 529:
	default:
		return 0, false
	}
	maximum := opts.MaxRetryDelay
	if maximum <= 0 {
		maximum = time.Minute
	}
	delay := 250 * time.Millisecond << min(attempt, 8)
	if v := res.Header.Get("Retry-After"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			delay = time.Duration(n) * time.Second
		} else if date, err := http.ParseTime(v); err == nil {
			delay = max(0, time.Until(date))
		} else {
			return 0, false
		}
	}
	return delay, delay <= maximum
}

var ErrStopped = errors.New("stream consumer stopped")

// Inspect only the error envelope. Never retain or return the provider body.
func OverflowResponse(provider string, data []byte) bool {
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(data, &envelope) == nil && len(envelope.Error) > 0 {
		data = envelope.Error
	}
	var fields struct {
		Code          json.RawMessage
		Type, Message string
	}
	var diagnostic string
	if json.Unmarshal(data, &fields) == nil {
		diagnostic = strings.TrimSpace(fields.Message + " " + fields.Type + " " + string(fields.Code))
	} else if json.Unmarshal(data, &diagnostic) != nil {
		diagnostic = string(data)
	}
	return ai.IsContextOverflow(ai.AssistantMessage{Provider: provider, StopReason: ai.StopReasonError, ErrorMessage: diagnostic}, 0)
}
