package catalog_test

import (
	"testing"

	"github.com/tokove/gi/ai/internal/catalog"
)

func TestDecodeCompatFields(t *testing.T) {
	const raw = `[{
		"id": "m",
		"name": "Model",
		"api": "openai-responses",
		"provider": "openai",
		"reasoning": true,
		"input": ["text"],
		"contextWindow": 128000,
		"maxTokens": 16384,
		"compat": {
			"forceAdaptiveThinking": true,
			"supportsMidConvoEffort": true,
			"supportsTemperature": false,
			"supportsReasoningEffort": false,
			"supportsLongCacheRetention": false
		}
	}]`
	models := catalog.Decode(raw)
	if len(models) != 1 {
		t.Fatalf("len(models) = %d, want 1", len(models))
	}
	m := models[0]
	if !m.AdaptiveThinking || !m.SupportsMidConversationEffort ||
		!m.DisableTemperature || !m.DisableReasoningEffort || !m.DisableLongCacheRetention {
		t.Fatalf("unexpected decoded compat flags: %+v", m)
	}
}
