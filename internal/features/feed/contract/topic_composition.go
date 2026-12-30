package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"io"
	"slices"
)

// ParseTopicComposition validates optional Wire hints without creating a query.
func (p TopicPlan) ParseTopicComposition(raw json.RawMessage) ([]PublicQuestion, error) {
	var result struct {
		Questions []struct {
			Subject int    `json:"subject"`
			Angle   string `json:"angle"`
		} `json:"questions"`
	}
	decode := json.NewDecoder(bytes.NewReader(raw))
	decode.DisallowUnknownFields()
	if err := decode.Decode(&result); err != nil {
		return nil, err
	}
	if err := decode.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, recorderr.ErrInvalid
	}
	if len(result.Questions) < 3 || len(result.Questions) > 5 {
		return nil, recorderr.ErrInvalid
	}
	questions := make([]PublicQuestion, 0, len(result.Questions))
	for _, choice := range result.Questions {
		angle := slices.Index(publicAngles, choice.Angle)
		if angle < 0 || choice.Subject < 1 || choice.Subject > len(p.Subjects) {
			return nil, recorderr.ErrInvalid
		}
		questions = append(questions, NewPublicQuestion(p.Subjects[choice.Subject-1], angle))
	}
	if !p.Approves(questions) {
		return nil, recorderr.ErrInvalid
	}
	return questions, nil
}
