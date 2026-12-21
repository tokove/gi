package compaction

import (
	"context"

	"github.com/tokove/gi/ai"
)

// BranchSummaryOptions controls the optional model request when switching
// branches. ReserveTokens leaves space for instructions and the response.
// Zero uses 16,384 tokens during navigation. ReplaceInstructions takes
// effect only with nonempty custom text.
type BranchSummaryOptions struct {
	ReserveTokens       int
	CustomInstructions  string
	ReplaceInstructions bool
}

// GenerateBranchSummary summarizes a chronological, budgeted branch suffix.
// NavigateTreeWithSummary applies ReserveTokens before calling this function.
// The function uses the supplied stream and never executes tools. The caller
// owns messages and prior file lists and must keep them immutable during use.
func GenerateBranchSummary(ctx context.Context, messages []ai.Message, previous Details, model ai.Model, stream ai.StreamFunc, opts ai.SimpleStreamOptions, options BranchSummaryOptions) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	history := serializeConversation(messages)
	if history == "" {
		return Result{}, nil
	}
	prompt := "Summarize the branch the user is leaving for later reference. " + checkpoint
	focus := options.CustomInstructions
	if options.ReplaceInstructions && focus != "" {
		prompt, focus = focus, ""
	}
	opts.MaxTokens = model.MaxTokens
	result, err := summarize(ctx, history, "", prompt, focus, model, stream, opts)
	if err != nil {
		return Result{}, err
	}
	result.addFiles(previous, messages)
	return result, nil
}
