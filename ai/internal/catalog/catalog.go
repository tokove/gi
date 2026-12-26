// Package catalog reads the pinned Pi model catalog embedded by each provider.
package catalog

import (
	"encoding/json"

	"github.com/tokove/gi/ai"
)

// Decode returns a fresh copy. Only pass build-time data checked by provider tests.
func Decode(data string) []ai.Model {
	var entries []struct {
		Type                     ai.ModelType
		Output                   []string
		ID, Name, API, Provider  string
		Reasoning                bool
		Input                    []string
		ContextWindow, MaxTokens int
		ThinkingLevelMap         map[ai.ThinkingLevel]string
		Cost                     struct {
			ai.ModelCost
			Tiers []ai.CostTier
		}
		Compat struct {
			ForceAdaptiveThinking      bool
			SupportsMidConvoEffort     bool
			SupportsTemperature        *bool
			SupportsReasoningEffort    *bool
			SupportsLongCacheRetention *bool
		}
	}
	if err := json.Unmarshal([]byte(data), &entries); err != nil {
		panic(err)
	}
	models := make([]ai.Model, len(entries))
	for i, e := range entries {
		models[i] = ai.Model{
			Type: e.Type, Output: e.Output,
			ID:                            e.ID,
			Name:                          e.Name,
			API:                           e.API,
			Provider:                      e.Provider,
			Reasoning:                     e.Reasoning,
			Input:                         e.Input,
			ContextWindow:                 e.ContextWindow,
			MaxTokens:                     e.MaxTokens,
			ThinkingLevelMap:              e.ThinkingLevelMap,
			Cost:                          e.Cost.ModelCost,
			CostTiers:                     e.Cost.Tiers,
			AdaptiveThinking:              e.Compat.ForceAdaptiveThinking,
			SupportsMidConversationEffort: e.Compat.SupportsMidConvoEffort,
			DisableTemperature:            e.Compat.SupportsTemperature != nil && !*e.Compat.SupportsTemperature,
			DisableReasoningEffort:        e.Compat.SupportsReasoningEffort != nil && !*e.Compat.SupportsReasoningEffort,
			DisableLongCacheRetention:     e.Compat.SupportsLongCacheRetention != nil && !*e.Compat.SupportsLongCacheRetention,
		}
	}
	return models
}
