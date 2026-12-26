package classifier

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tokove/gi/ai"
)

type response struct {
	ID, ResponseID, State string
	Success               *bool
	Result                *response
	Answers, Usage        json.RawMessage
}

func usage(raw json.RawMessage, m ai.Model) (*ai.Usage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if m.API == "pi-decision" {
		var u ai.Usage
		if err := json.Unmarshal(raw, &u); err != nil {
			return nil, err
		}
		return &u, nil
	}
	var v struct {
		Input   int `json:"input_tokens"`
		Output  int `json:"output_tokens"`
		Details struct {
			Cached  int `json:"cached_tokens"`
			Written int `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
		Cost *float64
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	r := min(v.Input, v.Details.Cached)
	w := min(v.Input-r, v.Details.Written)
	u := ai.Usage{Input: v.Input - r - w, Output: v.Output, CacheRead: r, CacheWrite: w, TotalTokens: v.Input + v.Output}
	u.Cost = ai.CalculateCost(m, u)
	if v.Cost != nil && *v.Cost >= 0 {
		u.Cost.Total = *v.Cost
	}
	return &u, nil
}

type answer struct {
	Name, Type, Choice                   string
	Score, Confidence, Probability, Noul *float64
	Probabilities                        json.RawMessage
}

func unit(v *float64) bool { return v != nil && *v >= 0 && *v <= 1 }
func answers(api string, raw json.RawMessage, qs map[string]ai.ClassifierQuestion) (map[string]ai.ClassifierAnswer, error) {
	byID := map[string]answer{}
	if api == "openai-decisions" {
		var a []answer
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, err
		}
		for _, v := range a {
			byID[v.Name] = v
		}
	} else if err := json.Unmarshal(raw, &byID); err != nil {
		return nil, err
	}
	out := make(map[string]ai.ClassifierAnswer, len(qs))
	for id, q := range qs {
		v := byID[id]
		a := ai.ClassifierAnswer{Type: q.Type}
		invalid := fmt.Errorf("classifier: missing or invalid answer for %q", id)
		switch q.Type {
		case ai.QuestionBool:
			typ := "bool"
			switch api {
			case "openai-decisions":
				typ = "predicate"
			case "typesafe-system-one", "cloudflare-workers-ai-system-one":
				typ = "noul"
				v.Probability = v.Noul
			}
			if v.Type != typ || !unit(v.Probability) {
				return nil, invalid
			}
			a.Probability = *v.Probability
		case ai.QuestionScore:
			if v.Type != "score" || !unit(v.Confidence) || v.Score == nil || *v.Score < 0 || *v.Score > float64(len(q.Levels)-1) {
				return nil, invalid
			}
			a.Score, a.Confidence = *v.Score, *v.Confidence
		case ai.QuestionChoice:
			if _, ok := q.Criteria[v.Choice]; !ok || v.Type != "choice" || !unit(v.Confidence) {
				return nil, invalid
			}
			a.Choice, a.Confidence = v.Choice, *v.Confidence
			probs := map[string]*float64{}
			if api == "openai-decisions" {
				var items []struct {
					Value       string
					Probability *float64
				}
				if json.Unmarshal(v.Probabilities, &items) != nil {
					return nil, invalid
				}
				for _, item := range items {
					probs[item.Value] = item.Probability
				}
			} else if json.Unmarshal(v.Probabilities, &probs) != nil {
				return nil, invalid
			}
			if len(probs) == 0 {
				return nil, invalid
			}
			a.Probabilities = map[string]float64{}
			for k, p := range probs {
				if _, ok := q.Criteria[k]; !ok || !unit(p) {
					return nil, invalid
				}
				a.Probabilities[k] = *p
			}
		default:
			return nil, errors.New("classifier: unknown question type")
		}
		out[id] = a
	}
	return out, nil
}
