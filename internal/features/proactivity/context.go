package proactivity

import (
	"strings"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func memoryDigest(text string) string {
	if fields := strings.Fields(text); len(fields) > 0 {
		return data.Digest(fields)
	}
	return ""
}

func ObservationTrigger(t data.Trigger, goals, progress, memory string, feedback map[string]string) *data.Trigger {
	t.Goals = data.Digest([]string{goals, progress})
	t.Memory = memory
	t.Feedback = data.Digest(feedback)
	return &t
}

func ContextSnapshot(value data.UserContext, err error) (*data.UserContext, string) {
	var digest string
	if err != nil {
		value = data.UserContext{Unavailable: true, Version: "unavailable"}
	} else {
		digest = memoryDigest(value.Memory)
		value.Version = data.Digest([]string{value.Identity, value.Soul, value.Memory})
		value.Identity = data.BoundContext(value.Identity, 8192)
		value.Soul = data.BoundContext(value.Soul, 8192)
		value.Memory = data.BoundContext(value.Memory, 24576)
	}
	return &value, digest
}

func PrepareContext(p *data.Packet) {
	// Keep the most recent context bounded without cutting UTF-8 sequences.
	for i := range p.Messages {
		if p.LocalResearch != nil {
			p.LocalResearch.Baseline = append(p.LocalResearch.Baseline, data.LocalMessageSource(p.SessionID, p.Messages[i]))
		}
		p.Messages[i].Text = data.BoundContext(p.Messages[i].Text, 4000)
	}
	for i, j := 0, len(p.Messages)-1; i < j; i, j = i+1, j-1 {
		p.Messages[i], p.Messages[j] = p.Messages[j], p.Messages[i]
	}
	for i := range p.Goals {
		if p.LocalResearch != nil {
			p.LocalResearch.Baseline = append(p.LocalResearch.Baseline, data.LocalGoalSource(p.SessionID, p.Goals[i]))
		}
		p.Goals[i].Body = data.BoundContext(p.Goals[i].Body, 4096)
	}
	for i := range p.Progress {
		if p.LocalResearch != nil {
			p.LocalResearch.Baseline = append(p.LocalResearch.Baseline, data.LocalProgressSource(p.SessionID, p.Progress[i]))
		}
		p.Progress[i].Body = data.BoundContext(p.Progress[i].Body, 2048)
	}
	p.Signature = data.ProactiveFactSignature(*p, data.ProactiveSourceIDs(*p))
}

func IncludeIdeas(p *data.Packet, builtins []ideasdata.Summary) {
	p.Ideas = builtins
	for _, i := range p.IdeaHistory {
		if i.Available {
			p.Ideas = append(p.Ideas, i.Summary)
		}
	}
}
