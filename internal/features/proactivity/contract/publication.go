package contract

import (
	"context"
	"time"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type CatalogEntry struct {
	Local            *LocalResearch
	SessionID        string
	Research         *CapabilityResearch
	Item             ideasdata.Summary
	Refs             []string
	Sources          []PublicSource
	ConnectorSources []ConnectorSource
}

type PendingResearch struct {
	Key, JobID string
	Raw        []byte
	Created    int64
	Sources    []ConnectorSource
}

type PublicationStore interface {
	CapabilityResearchCurrent(ctx context.Context, sessionID string, research *CapabilityResearch) error
	SetResearchPlans(plans []string)
	CheckConnectorBindings(checkCtx context.Context, plans []string, sources []ConnectorSource) error
	CheckObservationOwner(ctx context.Context, p Packet) error
	CheckObservationLease(ctx context.Context, work workdata.Work, p Packet) error
	DueResearch(ctx context.Context, now time.Time) ([]PendingResearch, error)
	ExpireResearch(ctx context.Context, item PendingResearch) error
	DeferResearch(ctx context.Context, key string, next time.Time) error
	DispatchResearch(fresh context.Context, item PendingResearch) error
	ReadMaintenance(ctx context.Context, w workdata.Work, p Packet, retired []IdeaRetirement, out *IdeaMaintenanceAdmission, initial bool) error
	RecheckMaintenance(ctx context.Context, w workdata.Work, p Packet, retired []IdeaRetirement, out *IdeaMaintenanceAdmission, stage string) error
	MaintenanceSources(ctx context.Context, id, session string) ([]PublicSource, error)
	PersistMaintenanceExclusions(ctx context.Context, w workdata.Work, b *IdeaMaintenanceBatch) error
	HasExecution(ctx context.Context, request string) (bool, error)
	ActivationSources(ctx context.Context, ideaID, session string) (string, []ConnectorSource, []PublicSource, bool, error)
	CommitExecution(ctx context.Context, ideaID string, input ideasdata.ExecuteInput) (ideasdata.Execution, error)
	LocalResearchCurrent(ctx context.Context, sid string, r *LocalResearch) error
	CatalogEntries(ctx context.Context) ([]CatalogEntry, error)
	CatalogLocal(checkCtx context.Context, items []CatalogEntry) (map[string]bool, error)
	CatalogPreferences(ctx context.Context, sources map[string][]string) (map[string]bool, map[string]string, error)
	OwnedIdea(ctx context.Context, id string) (ideasdata.Detail, CatalogEntry, error)
	ClaimProactiveDelivery(ctx context.Context, now time.Time) (DeliveryPacket, *DeliveryDecision, error)
	RejectDelivery(settle context.Context, packet DeliveryPacket, permanent bool) error
	SaveDelivery(ctx context.Context, packet DeliveryPacket, value DeliveryDecision) error
	CommitDelivery(ctx context.Context, packet DeliveryPacket, decision DeliveryDecision) error
	CheckDeliveryLease(ctx context.Context, packet DeliveryPacket) error
	CheckResolution(ctx context.Context, work workdata.Work, original Packet) error
	SaveResolution(ctx context.Context, work workdata.Work, original Packet, admitted []ConnectorSource, resolution ConnectorResolution, unavailableIDs []string) (Packet, error)
	PrepareSelection(ctx context.Context, work workdata.Work, b *IdeaMaintenanceBatch) error
	CommitSelection(ctx context.Context, work workdata.Work, prepared PreparedSelection) error
	IdeaReadCurrent(ctx context.Context, id, session string, sources []PublicSource, local *LocalResearch, capability *CapabilityResearch) bool
}

type PublicationService interface {
	ExecuteIdea(ctx context.Context, ideaID string, input ideasdata.ExecuteInput) (ideasdata.Execution, error)
	IdeaCatalog(ctx context.Context) ([]ideasdata.Summary, error)
	IdeaDetail(ctx context.Context, id string) (ideasdata.Detail, error)
	SetConnectorResearch(plans []string, authorize func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error))
	FreshConnectorResearch(ctx context.Context, sources []ConnectorSource) (context.Context, error)
	ValidateProactiveSources(ctx context.Context, work workdata.Work, p Packet) error
	DispatchConnectorResearch(ctx context.Context, now time.Time) error
	SetProactiveDeliveryReviewer(review func(context.Context, DeliveryPacket) (DeliveryDecision, error))
	DispatchProactiveDelivery(ctx context.Context, now time.Time) error
	CheckDeliverySources(ctx context.Context, packet DeliveryPacket) error
	PublishDelivery(ctx context.Context, packet DeliveryPacket, decision DeliveryDecision) error
	ValidateProactiveDeliverySnapshot(ctx context.Context, packet DeliveryPacket) error
	LoadIdeaMaintenanceV2(ctx context.Context, w workdata.Work, p Packet, retired []IdeaRetirement) (IdeaMaintenanceAdmission, error)
	CheckIdeaMaintenanceV2(ctx context.Context, w workdata.Work, p Packet, candidates []IdeaMaintenanceCandidate, excluded []IdeaMaintenanceExclusion, retired []IdeaRetirement, stage string) (IdeaMaintenanceAdmission, error)
	FreshMaintenancePublicV2(ctx context.Context, session string, candidates []IdeaMaintenanceCandidate, excluded []IdeaMaintenanceExclusion, stage string) (context.Context, []IdeaMaintenanceExclusion, error)
	SetPublicReader(reader func(context.Context, string) (publicwebcontract.Page, error))
	FreshPublicResearch(ctx context.Context, session string, sources []PublicSource) (context.Context, error)
	ResolveProactiveSources(ctx context.Context, work workdata.Work, original Packet) (Packet, error)
	FinishProactivity(ctx context.Context, work workdata.Work, p Packet, proposal Proposal, selection Selection) error
	FinishIdeas(ctx context.Context, work workdata.Work, p Packet, proposal Proposal, selection Selection) error
}
