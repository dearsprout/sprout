package proactivity

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"time"
)

func NewPublicSource(topic string, page publicweb.Page, notes string, at time.Time) proactivitydata.PublicSource {
	s := proactivitydata.PublicSource{TopicID: topic, QueryVersion: proactivitydata.ResearchVersion, QueryDigest: proactivitydata.Digest(proactivitydata.PublicQuery(topic)), URL: page.FinalURL, Notes: notes, RetrievedAt: at.UTC(), ExpiresAt: at.UTC().Add(24 * time.Hour)}
	s.Page = &page
	s.ContentDigest = s.ComputeContentDigest()
	s.ID = ""
	s.ID = "public:" + proactivitydata.Digest(s)
	return s
}
