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
			if ai.IsContextOverflow(providerFailure(model.Provider, data), 0) {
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

// StreamFailure classifies the provider diagnostic before discarding it.
// Keep only a recognized category in history so the host's retry policy
// can make the same decision without access to the original event.
func StreamFailure(msg *ai.AssistantMessage, data []byte) error {
	failure := providerFailure(msg.Provider, data)
	if ai.IsContextOverflow(failure, 0) {
		return ai.ErrContextOverflow
	}
	if ai.IsRetryableAssistantError(failure, nil) {
		msg.ErrorMessage = "Upstream request failed"
		return errors.New(msg.ErrorMessage)
	}
	return fmt.Errorf("ai: %s stream failed", msg.API)
}

// Inspect only error fields, never arbitrary output or request metadata.
// The temporary message can contain private data and must not be returned to the host.
func providerFailure(provider string, data []byte) ai.AssistantMessage {
	m := ai.AssistantMessage{Provider: provider, StopReason: ai.StopReasonError}
	data = bytes.TrimSpace(data)
	var envelope struct {
		Error    *json.RawMessage
		Response struct{ Error *json.RawMessage }
	}
	if json.Unmarshal(data, &envelope) == nil {
		if envelope.Response.Error != nil {
			data = *envelope.Response.Error
		} else if envelope.Error != nil {
			data = *envelope.Error
		}
	}
	var fields struct {
		Code          json.RawMessage
		Type, Message string
	}
	if json.Unmarshal(data, &fields) == nil {
		// Preserve the field names used to distinguish api_error and quota codes.
		if len(fields.Code) > 0 && (fields.Code[0] == '{' || fields.Code[0] == '[') {
			fields.Code = nil
		}
		m.ErrorMessage = strings.TrimSpace(fields.Message)
		if fields.Type != "" || len(fields.Code) != 0 {
			m.ErrorMessage += fmt.Sprintf(` "type":%q "code":%s`, fields.Type, fields.Code)
		}
	} else if !json.Valid(data) {
		m.ErrorMessage = string(data)
	} else if len(data) > 0 && data[0] == '"' {
		_ = json.Unmarshal(data, &m.ErrorMessage)
	}
	return m
}
