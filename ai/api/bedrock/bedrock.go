// Package bedrock implements Amazon Bedrock ConverseStream.
package bedrock

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

type object = map[string]any

// Options sets ConverseStream request options. Region overrides AWS_REGION.
type Options struct {
	Region         string
	ToolChoice     ai.ToolChoice
	Reasoning      string
	ThinkingBudget int
}

// API binds a trusted endpoint or selects the regional AWS endpoint if empty.
// Without a bearer token requests are signed using the AWS credential chain.
func API(endpoint string) ai.ProviderStreams {
	raw := func(ctx context.Context, m ai.Model, in ai.Context, opts ai.StreamOptions) ai.EventStream {
		return ai.NewEventStream(func(yield func(ai.StreamEvent) bool) {
			cfg, _ := opts.ProtocolOptions.(Options)
			region := cfg.Region
			if region == "" {
				region = os.Getenv("AWS_REGION")
			}
			if region == "" {
				region = os.Getenv("AWS_DEFAULT_REGION")
			}
			if parts := strings.SplitN(m.ID, ":", 6); len(parts) == 6 && parts[0] == "arn" && parts[2] == "bedrock" {
				region = parts[3]
			}
			if opts.APIKey == "" && opts.Headers.Get("Authorization") == "" {
				opts.APIKey = os.Getenv("AWS_BEARER_TOKEN_BEDROCK")
			}
			if opts.APIKey == "" && opts.Headers.Get("Authorization") == "" {
				client := opts.HTTPClient
				if client == nil {
					client = http.DefaultClient
				}
				conf, err := config.LoadDefaultConfig(ctx, config.WithHTTPClient(client))
				if err != nil {
					yield(ai.ErrorEvent(ai.AssistantMessage{Model: m.ID, Provider: m.Provider, API: m.API}, err))
					return
				}
				if region == "" {
					region = conf.Region
				}
				c := *client
				next := c.Transport
				if next == nil {
					next = http.DefaultTransport
				}
				c.Transport = transport(func(r *http.Request) (*http.Response, error) {
					signed := r.Clone(r.Context())
					err := sign(signed, region, conf.Credentials.Retrieve)
					if err != nil {
						r.Body.Close()
						return nil, err
					}
					return next.RoundTrip(signed)
				})
				opts.HTTPClient = &c
			}
			if region == "" {
				region = "us-east-1"
			}
			host := strings.TrimRight(endpoint, "/")
			if host == "" {
				if strings.Trim(region, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
					yield(ai.ErrorEvent(ai.AssistantMessage{Model: m.ID, Provider: m.Provider, API: m.API}, errors.New("bedrock: invalid region")))
					return
				}
				suffix := "amazonaws.com"
				if strings.HasPrefix(region, "cn-") {
					suffix += ".cn"
				}
				host = "https://bedrock-runtime." + region + "." + suffix
			}
			d := decoder{blocks: wire.Blocks{}, redacted: map[int][]byte{}}
			encode := func(o *wire.Output, in ai.Context, x ai.StreamOptions) (string, http.Header, any, wire.Decode, error) {
				h := wire.Bearer(x.APIKey)
				h.Set("Accept", "application/vnd.amazon.eventstream")

				return host + "/model/" + url.PathEscape(m.ID) + "/converse-stream", h, request(m, ai.ResolveTranscript(in, false), x, cfg), d.decode, nil
			}
			wire.APIWithReader(encode, wire.BaseOptions, d.read).Stream(ctx, m, in, opts)(yield)
		})
	}
	return ai.ProviderStreams{Stream: raw, StreamSimple: func(ctx context.Context, m ai.Model, in ai.Context, x ai.SimpleStreamOptions) ai.EventStream {
		opts := wire.BaseOptions(m, in, x)
		cfg, _ := opts.ProtocolOptions.(Options)
		cfg.ToolChoice = x.ToolChoice
		cfg.Reasoning, cfg.ThinkingBudget = wire.Reasoning(m, x)
		if cfg.ToolChoice != "" && cfg.ToolChoice != ai.ToolChoiceAuto && cfg.ToolChoice != ai.ToolChoiceNone {
			return ai.NewEventStream(func(y func(ai.StreamEvent) bool) {
				y(ai.ErrorEvent(ai.AssistantMessage{Model: m.ID, Provider: m.Provider, API: m.API}, errors.New("bedrock: invalid tool choice")))
			})
		}
		opts.ProtocolOptions = cfg
		return raw(ctx, m, in, opts)
	}}
}

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

// Sign the final payload on every attempt, after host request hooks.
func sign(req *http.Request, region string, retrieve func(context.Context) (aws.Credentials, error)) error {
	creds, err := retrieve(req.Context())
	if err != nil {
		return fmt.Errorf("bedrock: credentials: %w", err)
	}
	body, err := req.GetBody()
	if err != nil {
		return err
	}
	defer body.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, body); err != nil {
		return err
	}
	return v4.NewSigner().SignHTTP(req.Context(), creds, req, fmt.Sprintf("%x", hash.Sum(nil)), "bedrock", region, time.Now())
}
