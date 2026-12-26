package wire

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/tokove/gi/ai"
)

// PostJSON shares the stream request hooks and redirect policy. Never follow
// URLs in the provider response to retrieve generated assets.
func PostJSON(ctx context.Context, m ai.Model, url string, body any, headers http.Header, x ai.StreamOptions, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	h := Bearer(x.APIKey)
	h.Set("Accept", "application/json")
	for k, v := range headers {
		h[k] = v
	}
	r, err := Post(ctx, m, url, data, h, x)
	if err != nil {
		return err
	}
	defer r.Close()
	const limit = 128 << 20
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if len(b) > limit {
		return errors.New("ai: oversized JSON response")
	}
	if err = json.Unmarshal(b, out); err != nil {
		return err
	}
	return ctx.Err()
}
