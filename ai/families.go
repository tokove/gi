package ai

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// ModelType identifies the operation a catalog entry supports.
type ModelType string

const (
	ModelTypeChat       ModelType = "chat"
	ModelTypeImage      ModelType = "image"
	ModelTypeClassifier ModelType = "classifier"
)

func (m Model) modelType() ModelType {
	if m.Type == "" {
		return ModelTypeChat
	}
	return m.Type
}

type modelKey struct {
	kind ModelType
	id   string
}

func (m Model) key() modelKey { return modelKey{m.modelType(), m.ID} }

// ImagesContext contains text and inline images in prompt order.
type ImagesContext struct{ Input []Content }

// ImagesOptions selects provider-supported image dimensions.
type ImagesOptions struct {
	StreamOptions
	AspectRatio, Size string
}

// AssistantImages is a completed image request. Output may include text.
type AssistantImages struct {
	API, Provider, Model, ResponseID string
	Output                           []Content
	Usage                            *Usage
	StopReason                       StopReason
	ErrorMessage                     string
	Timestamp                        int64
}

// QuestionType selects how the classifier interprets the criteria.
type QuestionType string

const (
	QuestionChoice QuestionType = "choice"
	QuestionScore  QuestionType = "score"
	QuestionBool   QuestionType = "bool"
)

// ClassifierQuestion uses Criteria for choice or bool (keys "true" and
// "false") and Levels for scores in ascending order.
type ClassifierQuestion struct {
	Type         QuestionType
	Instructions string
	Criteria     map[string]string
	Levels       []string
}

// ClassifierContext supplies the same state and images to all questions.
type ClassifierContext struct {
	State     map[string]any
	Images    []ImageContent
	Questions map[string]ClassifierQuestion
}

// ClassifierAnswer contains the fields selected by Type. Bool uses
// Probability. Choice and score include Confidence.
type ClassifierAnswer struct {
	Type                           QuestionType
	Choice                         string
	Probabilities                  map[string]float64
	Score, Confidence, Probability float64
}

// ClassifierResult keys answers by the original question IDs.
type ClassifierResult struct {
	API, Provider, Model, ResponseID string
	Answers                          map[string]ClassifierAnswer
	Usage                            *Usage
	StopReason                       StopReason
	ErrorMessage                     string
	Timestamp                        int64
}

// ImagesFunc generates a single response and honors cancellation.
type ImagesFunc func(context.Context, Model, ImagesContext, ImagesOptions) (AssistantImages, error)

// ClassifierFunc evaluates one set of questions and honors cancellation.
type ClassifierFunc func(context.Context, Model, ClassifierContext, StreamOptions) (ClassifierResult, error)

func (ms *Models) resolveOperation(ctx context.Context, m Model, kind ModelType, x StreamOptions) (Provider, StreamOptions, error) {
	if err := ctx.Err(); err != nil {
		return Provider{}, x, err
	}
	p, err := ms.lookupProvider(m.Provider)
	if err != nil {
		return p, x, err
	}
	if m.modelType() != kind || kind == ModelTypeImage && p.Images[m.API] == nil || kind == ModelTypeClassifier && p.Classifiers[m.API] == nil {
		return p, x, fmt.Errorf("ai: no %s binding for %q on %q", kind, m.API, p.ID)
	}
	x, err = ms.options(ctx, p, m, x)
	if err == nil {
		err = ctx.Err()
	}
	return p, x, err
}

func operationFailure(ctx context.Context, err error) (StopReason, error) {
	if ctx.Err() != nil {
		return StopReasonAborted, ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return StopReasonAborted, err
	}
	return StopReasonError, err
}

// GenerateImages dispatches to the image binding with resolved credentials.
func (ms *Models) GenerateImages(ctx context.Context, m Model, in ImagesContext, opts ImagesOptions) (AssistantImages, error) {
	start := time.Now().UnixMilli()
	p, x, err := ms.resolveOperation(ctx, m, ModelTypeImage, opts.StreamOptions)
	var out AssistantImages
	if err == nil {
		opts.StreamOptions = x
		out, err = p.Images[m.API](ctx, m, in, opts)
	}
	out.API, out.Provider, out.Model, out.Timestamp = m.API, m.Provider, m.ID, start
	if err != nil || ctx.Err() != nil {
		out.StopReason, err = operationFailure(ctx, err)
		out.ErrorMessage = err.Error()
	} else if out.StopReason == "" {
		out.StopReason = StopReasonStop
	}
	return out, err
}

// Classify dispatches to the classifier binding with resolved credentials.
func (ms *Models) Classify(ctx context.Context, m Model, in ClassifierContext, opts StreamOptions) (ClassifierResult, error) {
	start := time.Now().UnixMilli()
	p, x, err := ms.resolveOperation(ctx, m, ModelTypeClassifier, opts)
	var out ClassifierResult
	if err == nil {
		out, err = p.Classifiers[m.API](ctx, m, in, x)
	}
	out.API, out.Provider, out.Model, out.Timestamp = m.API, m.Provider, m.ID, start
	if err != nil || ctx.Err() != nil {
		out.StopReason, err = operationFailure(ctx, err)
		out.ErrorMessage = err.Error()
	} else if out.StopReason == "" {
		out.StopReason = StopReasonStop
	}
	return out, err
}

func filterType(models []Model, kind ModelType) []Model {
	return slices.DeleteFunc(models, func(m Model) bool { return m.modelType() != kind })
}

// ModelsOfType returns a detached filtered catalog.
func (ms *Models) ModelsOfType(kind ModelType, providerID ...string) ([]Model, error) {
	models, err := ms.AllModels(providerID...)
	return filterType(models, kind), err
}

// AvailableOfType filters AllAvailable by operation.
func (ms *Models) AvailableOfType(ctx context.Context, kind ModelType, providerID ...string) ([]Model, error) {
	models, err := ms.AllAvailable(ctx, providerID...)
	return filterType(models, kind), err
}
