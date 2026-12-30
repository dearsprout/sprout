package contract

type ReviewBinding struct {
	ItemID       string `json:"itemId"`
	TargetDigest string `json:"targetDigest"`
	Fulfilled    bool   `json:"fulfilled"`
	Quote        string `json:"quote"`
}

type Assessment struct {
	Key             string          `json:"key"`
	Digest          string          `json:"digest"`
	Feasibility     int             `json:"feasibility"`
	Personalization int             `json:"personalization"`
	Novelty         int             `json:"novelty"`
	Value           int             `json:"value"`
	Craft           int             `json:"craft"`
	Reason          string          `json:"reason"`
	DuplicateOf     string          `json:"duplicateOf,omitempty"`
	Bindings        []ReviewBinding `json:"bindings"`
}

func (a Assessment) Deliverable() bool {
	if a.Feasibility < 3 || a.Personalization < 3 || a.Novelty < 3 || a.Value < 3 || a.DuplicateOf != "" {
		return false
	}
	for _, item := range a.Bindings {
		if !item.Fulfilled {
			return false
		}
	}
	return true
}
